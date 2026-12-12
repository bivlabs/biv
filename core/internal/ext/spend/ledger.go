package spend

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

var (
	ErrOverLimit    = errors.New("over_limit")
	ErrUnmeasurable = errors.New("unmeasurable")
)

type Refusal struct {
	Kind          error
	Service, Tool string
	Price         *Amount
	Spent, Limit  Amount
}

func (r *Refusal) Unwrap() error   { return r.Kind }
func (r *Refusal) Outcome() string { return r.Kind.Error() }

func (r *Refusal) Error() string {
	switch {
	case r.Kind == ErrOverLimit:
		return fmt.Sprintf("Biv did not call %s: one call costs %s, and %s of the %s daily limit for %s is already spent today. "+
			"Only the person can change this limit; do not try another way.", r.Tool, r.Price, r.Spent, r.Limit, r.Service)
	case r.Tool == "":
		return fmt.Sprintf("%s has no tool that declares a price in %s, so Biv cannot keep a limit for it; nothing was set.", r.Service, r.Limit.Currency)
	default:
		return fmt.Sprintf("Biv did not call %s: %s has a daily spending limit in %s and this tool declares no price in it, "+
			"so Biv cannot keep the limit with it. Only the person can change this limit.", r.Tool, r.Service, r.Limit.Currency)
	}
}

type Ledger struct {
	db   *sqlite.DB
	now  func() time.Time
	zone *time.Location
}

type Status struct {
	Service    string   `json:"service"`
	Limit      *Amount  `json:"limit,omitempty"`
	SpentToday []Amount `json:"spent_today"`
}

func Open(ctx context.Context, db *sqlite.DB, now func() time.Time, zone *time.Location) (*Ledger, error) {
	scripts, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return nil, err
	}
	if err := sqlite.MigrateSet(ctx, db, "ext_spend", scripts); err != nil {
		return nil, err
	}
	return &Ledger{db, now, zone}, nil
}

func (l *Ledger) day() string { return l.now().In(l.zone).Format(time.DateOnly) }

func (l *Ledger) Reserve(ctx context.Context, service, tool, callID string, price *Amount) (charge int64, err error) {
	day := l.day()
	err = l.db.Write(ctx, func(tx *sql.Tx) error {
		limit, ok, err := readLimit(ctx, tx, service)
		if err != nil {
			return err
		}
		if ok {
			if price == nil || price.Currency != limit.Currency {
				return &Refusal{Kind: ErrUnmeasurable, Service: service, Tool: tool, Limit: limit}
			}
			spent, err := spentOn(ctx, tx, service, day, limit.Currency)
			if err != nil {
				return err
			}
			if spent.Micros+price.Micros > limit.Micros {
				return &Refusal{Kind: ErrOverLimit, Service: service, Tool: tool, Price: price, Spent: spent, Limit: limit}
			}
		}
		if price == nil {
			return nil
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO ext_spend_charges(service,tool,call_id,day,currency,micros,source) VALUES(?,?,?,?,?,?,'declared')`,
			service, tool, callID, day, price.Currency, price.Micros)
		if err != nil {
			return err
		}
		charge, err = res.LastInsertId()
		return err
	})
	return charge, err
}

func (l *Ledger) Settle(ctx context.Context, charge int64, reported *Amount) error {
	if charge == 0 || reported == nil {
		return nil
	}
	return l.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE ext_spend_charges SET micros=?, source='reported' WHERE id=? AND currency=?`,
			reported.Micros, charge, reported.Currency)
		return err
	})
}

func (l *Ledger) SetLimit(ctx context.Context, service string, limit *Amount, offered []Amount) (Status, error) {
	if limit != nil && !slices.ContainsFunc(offered, func(p Amount) bool { return p.Currency == limit.Currency }) {
		return Status{}, &Refusal{Kind: ErrUnmeasurable, Service: service, Limit: *limit}
	}
	s := Status{Service: service}
	day := l.day()
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		if limit == nil {
			_, err = tx.ExecContext(ctx, `DELETE FROM ext_spend_limits WHERE service=?`, service)
		} else {
			_, err = tx.ExecContext(ctx, `INSERT INTO ext_spend_limits(service,currency,micros,period) VALUES(?,?,?,'day')
				ON CONFLICT(service) DO UPDATE SET currency=excluded.currency, micros=excluded.micros`, service, limit.Currency, limit.Micros)
		}
		if err != nil {
			return err
		}
		return status(ctx, tx, &s, day)
	})
	return s, err
}

func (l *Ledger) Status(ctx context.Context, service string) (Status, error) {
	s := Status{Service: service}
	day := l.day()
	err := l.db.Read(ctx, func(tx *sql.Tx) error { return status(ctx, tx, &s, day) })
	return s, err
}

func status(ctx context.Context, tx *sql.Tx, s *Status, day string) error {
	limit, ok, err := readLimit(ctx, tx, s.Service)
	if err != nil {
		return err
	}
	if ok {
		s.Limit = &limit
	}
	rows, err := tx.QueryContext(ctx, `SELECT currency, SUM(micros) FROM ext_spend_charges WHERE service=? AND day=? GROUP BY currency ORDER BY currency`, s.Service, day)
	if err != nil {
		return err
	}
	defer rows.Close()
	s.SpentToday = []Amount{}
	for rows.Next() {
		var a Amount
		if err := rows.Scan(&a.Currency, &a.Micros); err != nil {
			return err
		}
		s.SpentToday = append(s.SpentToday, a)
	}
	return rows.Err()
}

func readLimit(ctx context.Context, tx *sql.Tx, service string) (Amount, bool, error) {
	var a Amount
	err := tx.QueryRowContext(ctx, `SELECT currency, micros FROM ext_spend_limits WHERE service=?`, service).Scan(&a.Currency, &a.Micros)
	if errors.Is(err, sql.ErrNoRows) {
		return a, false, nil
	}
	return a, err == nil, err
}

func spentOn(ctx context.Context, tx *sql.Tx, service, day, currency string) (Amount, error) {
	a := Amount{Currency: currency}
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(micros),0) FROM ext_spend_charges WHERE service=? AND day=? AND currency=?`,
		service, day, currency).Scan(&a.Micros)
	return a, err
}
