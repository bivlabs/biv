package memory

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

type sqlLog struct{ db *sqlite.DB }

func OpenSQL(ctx context.Context, db *sqlite.DB) (*Store, error) {
	migrations, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return nil, err
	}
	if err = sqlite.MigrateSet(ctx, db, "memory", migrations); err != nil {
		return nil, err
	}
	log := sqlLog{db}
	var pending bool
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM memory_pending_purge)").Scan(&pending)
	}); err != nil {
		return nil, err
	}
	if pending {
		if err := log.finishErase(ctx); err != nil {
			return nil, err
		}
	}
	return openLog(ctx, log)
}

func (sqlLog) Close() error { return nil }

func (log sqlLog) append(ctx context.Context, r Record) error {
	return log.db.Write(ctx, func(tx *sql.Tx) error {
		if err := insertEvent(ctx, tx, r); err != nil {
			return err
		}
		return (projection{tx, "main."}).apply(ctx, r)
	})
}

func insertEvent(ctx context.Context, tx *sql.Tx, r Record) error {
	c, o := r.Change, r.Origin
	kind, scope, workspace, id, req, expected := "change", c.Scope, c.Workspace, c.ID, c.RequestID, c.ExpectedRevision
	switch {
	case r.Applicability != nil:
		a := r.Applicability
		kind, scope, workspace, id, req, expected = "applicability", a.Scope, a.Workspace, a.ID, a.RequestID, a.ExpectedRevision
	case r.Control != nil:
		c := r.Control.Change
		kind, scope, workspace, id, req, expected = "control", r.Control.MemoryScope, c.Workspace, c.SessionID, c.RequestID, c.ExpectedRevision
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO memory_event(rev,kind,at_ns,origin_kind,origin_run,tool_call,goal,operation,policy_sha,scope,workspace,entity_id,request_id,expected_rev,raw)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, r.Revision, kind, r.Time.UnixNano(), o.Kind, o.RunID, o.ToolCallID, o.GoalID, o.OperationID, o.PolicySHA256, scope, workspace, id, req, expected, []byte(r.raw))
	return err
}

func (log sqlLog) replay(ctx context.Context, s *Store) error {
	return log.db.Write(ctx, func(tx *sql.Tx) error {
		if err := readEvents(ctx, tx, s); err != nil {
			return err
		}
		return verifyProjections(ctx, tx, s.records)
	})
}

func readEvents(ctx context.Context, tx *sql.Tx, s *Store) error {
	rows, err := tx.QueryContext(ctx, "SELECT rev,raw FROM memory_event ORDER BY rev")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var rev uint64
		var raw []byte
		if err := rows.Scan(&rev, &raw); err != nil {
			return err
		}
		if rev != uint64(len(s.records))+1 {
			return fmt.Errorf("%w: invalid memory event sequence", ErrInvalid)
		}
		size := len(raw) + 1
		if s.size+int64(size) > maxLedger {
			return fmt.Errorf("%w: memory ledger exceeds 64 MiB", ErrInvalid)
		}
		if err := s.replayRecord(raw, size); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (log sqlLog) replace(ctx context.Context, previous, records []Record) error {
	readyToCommit := false
	err := log.db.Write(ctx, func(tx *sql.Tx) error {
		for _, t := range summaryTables {
			if _, err := tx.ExecContext(ctx, "DELETE FROM main."+t.name); err != nil {
				return err
			}
		}
		p := projection{tx, "main."}
		for i, r := range records {
			switch {
			case i >= len(previous):
				if err := insertEvent(ctx, tx, r); err != nil {
					return err
				}
			case !bytes.Equal(previous[i].raw, r.raw):
				if _, err := tx.ExecContext(ctx, "UPDATE memory_event SET raw=? WHERE rev=?", []byte(r.raw), r.Revision); err != nil {
					return err
				}
			}
			if err := p.apply(ctx, r); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO memory_pending_purge (id) VALUES (1)"); err != nil {
			return err
		}
		readyToCommit = true
		return nil
	})
	if err != nil && readyToCommit {
		return errors.Join(ErrUncertain, err)
	}
	return err
}

func (log sqlLog) finishErase(ctx context.Context) error {
	if err := log.db.Checkpoint(ctx); err != nil {
		return errors.Join(ErrUncertain, err)
	}
	if err := log.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM memory_pending_purge")
		return err
	}); err != nil {
		return errors.Join(ErrUncertain, err)
	}
	return nil
}
