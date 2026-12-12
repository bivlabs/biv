package storagemigrate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

const (
	RestoreBroughtBack  = "brought_back"
	RestoreAlreadyHere  = "already_here"
	RestoreKept         = "kept"
	RestoreKeptRemoved  = "kept_removed"
	RestoreAsksAgain    = "asks_again"
	restoreKindSetting  = "setting"
	restoreKindSkill    = "skill"
	restoreKindMemory   = "memory"
	restoreKindChat     = "conversation"
	restoreKindHistory  = "history"
	restoreMemoryPrefix = "restore_"
)

type restoreTable struct {
	name, kind string
	keys       []string
	unit       bool
	refuses    [2]string
}

var restoreTables = []restoreTable{
	{"user_language", restoreKindSetting, []string{"id"}, false, [2]string{}},
	{"roster_default", restoreKindSetting, []string{"id"}, false, [2]string{}},
	{"roster_slot", restoreKindSetting, []string{"position"}, true, [2]string{}},
	{"default_effort", restoreKindSetting, []string{"id"}, false, [2]string{}},
	{"default_plan_switch", restoreKindSetting, []string{"id"}, false, [2]string{}},
	{"user_picture_setting", restoreKindSetting, []string{"id"}, false, [2]string{}},
	{"consent", restoreKindSetting, []string{"kind", "subject"}, false, [2]string{"decision", "deny"}},
	{"ext_trust_records", restoreKindSetting, []string{"kind", "origin", "subject_id"}, false, [2]string{"decision", "declined"}},
	{"ext_plugin_selection", restoreKindSetting, []string{"name"}, false, [2]string{}},
	{"ext_spend_limits", restoreKindSetting, []string{"service"}, false, [2]string{}},
	{"conversation_route", restoreKindSetting, []string{"thread"}, false, [2]string{}},
	{"conversation_effort", restoreKindSetting, []string{"thread"}, false, [2]string{}},
	{"conversation_plan_switch", restoreKindSetting, []string{"thread"}, false, [2]string{}},
	{"skills_catalog", restoreKindSkill, []string{"name"}, false, [2]string{}},
}

var restoreSeeds = map[string][]any{
	"skills_catalog:state": {"state", `{"version":1,"workspaces":{}}`},
}

type restoreRows struct {
	cols []string
	rows [][]any
}

func restoreHasTable(ctx context.Context, tx *sql.Tx, name string) (bool, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table' AND name=?`, name).Scan(&n)
	return n == 1, err
}

func readRestoreRows(ctx context.Context, tx *sql.Tx, query string, args ...any) (r restoreRows, err error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return r, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	if r.cols, err = rows.Columns(); err != nil {
		return r, err
	}
	for rows.Next() {
		row := make([]any, len(r.cols))
		ptrs := make([]any, len(row))
		for i := range row {
			ptrs[i] = &row[i]
		}
		if err = rows.Scan(ptrs...); err != nil {
			return r, err
		}
		r.rows = append(r.rows, row)
	}
	return r, rows.Err()
}

func mergeRestoreTables(ctx context.Context, backup, stage *sqlite.DB) (items []RestoreItem, err error) {
	err = stage.Write(ctx, func(tx *sql.Tx) error {
		items = nil
		for _, t := range restoreTables {
			var from restoreRows
			present := false
			if err := backup.Read(ctx, func(btx *sql.Tx) (err error) {
				if present, err = restoreHasTable(ctx, btx, t.name); err != nil || !present {
					return err
				}
				from, err = readRestoreRows(ctx, btx, "SELECT * FROM "+t.name+" ORDER BY "+strings.Join(t.keys, ", "))
				return err
			}); err != nil {
				return err
			}
			if !present || len(from.rows) == 0 {
				continue
			}
			got, err := mergeRestoreTable(ctx, tx, t, from)
			if err != nil {
				return fmt.Errorf("%s: %w", t.name, err)
			}
			items = append(items, got...)
		}
		return nil
	})
	return items, err
}

func mergeRestoreTable(ctx context.Context, tx *sql.Tx, t restoreTable, from restoreRows) ([]RestoreItem, error) {
	insert := "INSERT INTO " + t.name + " (" + strings.Join(from.cols, ", ") + ") VALUES (?" + strings.Repeat(", ?", len(from.cols)-1) + ")"
	if t.unit {
		live, err := readRestoreRows(ctx, tx, "SELECT * FROM "+t.name+" ORDER BY "+strings.Join(t.keys, ", "))
		if err != nil || !slices.Equal(live.cols, from.cols) {
			return nil, errors.Join(err, errRestoreColumns(live.cols, from.cols))
		}
		item := RestoreItem{Kind: t.kind, Key: t.name}
		switch {
		case len(live.rows) == 0:
			for _, row := range from.rows {
				if _, err := tx.ExecContext(ctx, insert, row...); err != nil {
					return nil, err
				}
			}
			item.Outcome, item.OverFresh = RestoreBroughtBack, true
		case reflect.DeepEqual(live.rows, from.rows):
			item.Outcome = RestoreAlreadyHere
		default:
			item.Outcome = RestoreKept
		}
		return []RestoreItem{item}, nil
	}
	where := strings.Join(t.keys, " = ? AND ") + " = ?"
	var items []RestoreItem
	for _, row := range from.rows {
		keys := restoreKeyValues(from.cols, row, t.keys)
		live, err := readRestoreRows(ctx, tx, "SELECT * FROM "+t.name+" WHERE "+where, keys...)
		if err != nil || !slices.Equal(live.cols, from.cols) {
			return nil, errors.Join(err, errRestoreColumns(live.cols, from.cols))
		}
		item := RestoreItem{Kind: t.kind, Key: restoreRowKey(t, keys)}
		seed, seeded := restoreSeeds[restoreRowKey(t, keys)]
		switch {
		case len(live.rows) == 0 && t.refuses[0] != "" && restoreKeyValues(from.cols, row, t.refuses[:1])[0] != t.refuses[1]:
			item.Outcome = RestoreAsksAgain
		case len(live.rows) == 0 || seeded && reflect.DeepEqual(live.rows[0], seed) && !reflect.DeepEqual(row, seed):
			if len(live.rows) != 0 {
				if _, err := tx.ExecContext(ctx, "DELETE FROM "+t.name+" WHERE "+where, keys...); err != nil {
					return nil, err
				}
			}
			if _, err := tx.ExecContext(ctx, insert, row...); err != nil {
				return nil, err
			}
			item.Outcome, item.OverFresh = RestoreBroughtBack, true
		case reflect.DeepEqual(live.rows[0], row):
			item.Outcome = RestoreAlreadyHere
		default:
			item.Outcome = RestoreKept
		}
		items = append(items, item)
	}
	return items, nil
}

func errRestoreColumns(live, from []string) error {
	if reflect.DeepEqual(live, from) {
		return nil
	}
	return fmt.Errorf("%w: columns differ from this profile's", ErrBackupDamaged)
}

func restoreKeyValues(cols []string, row []any, keys []string) []any {
	var out []any
	for _, k := range keys {
		for i, c := range cols {
			if c == k {
				out = append(out, row[i])
			}
		}
	}
	return out
}

func restoreRowKey(t restoreTable, keys []any) string {
	if len(t.keys) == 1 && t.keys[0] == "id" {
		return t.name
	}
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprint(k)
	}
	return t.name + ":" + strings.Join(parts, "/")
}

func mergeRestoreMemory(ctx context.Context, backup, stage *sqlite.DB) (items []RestoreItem, err error) {
	var keys []memory.Key
	if err = backup.Read(ctx, func(tx *sql.Tx) error {
		if present, err := restoreHasTable(ctx, tx, "memory_current"); err != nil || !present {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT scope, workspace, id FROM memory_current
			WHERE retracted = 0 AND erased = 0 ORDER BY scope, workspace, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k memory.Key
			if err := rows.Scan(&k.Scope, &k.Workspace, &k.ID); err != nil {
				return err
			}
			keys = append(keys, k)
		}
		return rows.Err()
	}); err != nil || len(keys) == 0 {
		return nil, err
	}
	from, err := memory.OpenSQL(ctx, backup)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, from.Close()) }()
	into, err := memory.OpenSQL(ctx, stage)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, into.Close()) }()
	for _, k := range keys {
		note, err := from.Get(k)
		if err != nil {
			return nil, err
		}
		item := RestoreItem{Kind: restoreKindMemory, Key: k.Scope + ":" + k.Workspace + ":" + k.ID}
		live, err := into.Get(k)
		switch {
		case errors.Is(err, memory.ErrNotFound):
			change := memory.Change{Key: k, RequestID: restoreRequestID(k, note.Content), Content: note.Content, Metadata: note.Metadata}
			if !note.Metadata.Typed() {
				change.Project = note.Project()
			}
			if _, err := into.Apply(ctx, change, memory.Origin{Kind: "owner"}); err != nil {
				return nil, fmt.Errorf("memory %s: %w", k.ID, err)
			}
			item.Outcome = RestoreBroughtBack
		case err != nil:
			return nil, err
		case !live.Retracted && !live.Erased && live.Content == note.Content &&
			reflect.DeepEqual(live.Metadata, note.Metadata) && live.Project() == note.Project():
			item.Outcome = RestoreAlreadyHere
		default:
			item.Outcome = RestoreKept
		}
		items = append(items, item)
	}
	return items, nil
}

func restoreRequestID(k memory.Key, content string) string {
	sum := sha256.Sum256([]byte(k.Scope + "\x00" + k.Workspace + "\x00" + k.ID + "\x00" + content))
	return restoreMemoryPrefix + hex.EncodeToString(sum[:16])
}

func restoreSignedIn(ctx context.Context, db *sqlite.DB) (signedIn bool, err error) {
	err = db.Read(ctx, func(tx *sql.Tx) error {
		if present, err := restoreHasTable(ctx, tx, "access_route"); err != nil || !present {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM access_route WHERE configured = 1)`).Scan(&signedIn)
	})
	return signedIn, err
}
