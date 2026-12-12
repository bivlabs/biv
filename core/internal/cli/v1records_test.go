package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/authflow"
	"github.com/bivlabs/biv/core/internal/desktop/consent"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/ext/spend"
	"github.com/bivlabs/biv/core/internal/ext/trust"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

const (
	v1RecordsProfile = "../testdata/v1records/profile"
	v1RecordsGolden  = "../testdata/v1records/profile.golden.json"
)

type v1RecordsState struct {
	Generation string                `json:"generation"`
	Schema     []string              `json:"schema"`
	Tables     map[string][][]any    `json:"tables"`
	Readings   v1RecordsStateReading `json:"readings"`
}

func TestV1RecordsProfileRereads(t *testing.T) {
	if os.Getenv("BIV_V1_RECORDS_UPDATE") == "records" {
		v1RecordsWriteProfile(t)
	}
	t.Setenv("TMPDIR", "/tmp")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := v1RecordsInstall(t, v1RecordsProfile)
	first, snapshot := v1RecordsOpen(t, dir)
	got, err := json.MarshalIndent(first, "", "  ")
	storageOK(t, err)
	got = append(got, '\n')
	if os.Getenv("BIV_V1_RECORDS_UPDATE") != "" {
		storageOK(t, os.WriteFile(v1RecordsGolden, got, 0644))
	}
	want, err := os.ReadFile(v1RecordsGolden)
	storageOK(t, err)
	if !bytes.Equal(got, want) {
		t.Fatalf("the version-1 profile reads differently from %s at byte %d", v1RecordsGolden, v1RecordsFirstDiff(got, want))
	}
	again := v1RecordsInstall(t, v1RecordsProfile)
	p := v1RecordsStatePath(t, again)
	storageOK(t, os.Remove(p))
	storageOK(t, os.Rename(snapshot, p))
	second, _ := v1RecordsOpen(t, again)
	if !reflect.DeepEqual(first, second) {
		a, _ := json.Marshal(first)
		b, _ := json.Marshal(second)
		i := v1RecordsFirstDiff(a, b)
		t.Fatalf("the re-encoded profile reads differently at byte %d: %s | %s", i, a[max(0, i-300):min(len(a), i+200)], b[max(0, i-300):min(len(b), i+200)])
	}
}

func v1RecordsOpen(t *testing.T, dir string) (v1RecordsState, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	files := v1RecordsProfileFiles(t, dir)
	release, err := server.LockInstance(dir)
	storageOK(t, err)
	defer func() { storageOK(t, release()) }()
	path, err := activeStatePath(dir)
	storageOK(t, err)
	if path == "" {
		t.Fatal("the version-1 profile has no active generation")
	}
	var st v1RecordsState
	st.Generation = filepath.Base(filepath.Dir(path))
	db, err := openActiveDB(ctx, path)
	storageOK(t, err)
	st.Schema, st.Tables = v1RecordsDump(t, ctx, db)
	snapshot := filepath.Join(t.TempDir(), "state.sqlite")
	storageOK(t, db.SnapshotInto(ctx, snapshot))
	storageOK(t, os.Chmod(snapshot, 0600))
	storageOK(t, db.Close())
	s, err := openRuntimeState(ctx, dir, path, backends(nil))
	storageOK(t, err)
	defer func() { storageOK(t, s.close()) }()
	if _, err := service.NewUploads(ctx, nil, s.db); err != nil {
		t.Fatal(err)
	}
	st.Readings = v1RecordsRead(t, ctx, dir, s)
	st.Readings.Files = files
	return st, snapshot
}

func v1RecordsDump(t *testing.T, ctx context.Context, db *sqlite.DB) ([]string, map[string][][]any) {
	t.Helper()
	var schema []string
	tables := map[string][][]any{}
	storageOK(t, db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT type, name, coalesce(sql, '') FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name`)
		if err != nil {
			return err
		}
		var names []string
		for rows.Next() {
			var kind, name, text string
			if err := rows.Scan(&kind, &name, &text); err != nil {
				rows.Close()
				return err
			}
			schema = append(schema, kind+" "+name+": "+text)
			if kind == "table" {
				names = append(names, name)
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, name := range names {
			list, err := v1RecordsRows(ctx, tx, name)
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			tables[name] = list
		}
		return nil
	}))
	return schema, tables
}

func v1RecordsRows(ctx context.Context, tx *sql.Tx, table string) ([][]any, error) {
	rows, err := tx.QueryContext(ctx, `SELECT * FROM "`+table+`"`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	list := [][]any{}
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		for i, v := range values {
			if b, ok := v.([]byte); ok {
				if utf8.Valid(b) && !bytes.ContainsRune(b, 0) {
					values[i] = "blob:" + string(b)
				} else {
					values[i] = "base64:" + base64.StdEncoding.EncodeToString(b)
				}
			}
		}
		list = append(list, values)
	}
	slices.SortFunc(list, func(a, b []any) int {
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		return bytes.Compare(x, y)
	})
	return append([][]any{v1RecordsAnyStrings(cols)}, list...), rows.Err()
}

func v1RecordsAnyStrings(list []string) []any {
	out := make([]any, len(list))
	for i, s := range list {
		out[i] = s
	}
	return out
}

type v1RecordsStateReading struct {
	MemoryNotes     []v1RecordsNote     `json:"memory_notes"`
	MemoryRecords   int                 `json:"memory_records"`
	MemoryControl   memory.ControlState `json:"memory_control"`
	MemoryNeverSet  memory.ControlState `json:"memory_control_never_set"`
	MemoryForgotten int                 `json:"memory_forgotten"`
	Applicability   int                 `json:"memory_applicability"`
	Roster          any                 `json:"roster"`
	Language        string              `json:"language"`
	PicturesLocal   bool                `json:"pictures_local"`
	PlanSwitch      bool                `json:"plan_switch"`
	Effort          string              `json:"effort"`
	Route           any                 `json:"conversation_route"`
	Quota           any                 `json:"quota"`
	Draft           drafts.Record       `json:"draft"`
	Consent         []consent.Decision  `json:"consent"`
	Packs           []string            `json:"skill_packs"`
	ClaudeCode      claudecode.Settings `json:"subscription_route"`
	Trust           []v1RecordsTrust    `json:"trust"`
	Spend           spend.Status        `json:"spend"`
	Access          []v1RecordsAccess   `json:"access"`
	Login           authflow.State      `json:"login"`
	Vault           map[string]bool     `json:"vault"`
	Files           []string            `json:"files"`
}

type v1RecordsNote struct {
	Key      memory.Key `json:"key"`
	Revision uint64     `json:"revision"`
	Erased   bool       `json:"erased"`
}

type v1RecordsTrust struct {
	Kind        trust.Kind        `json:"kind"`
	Origin      trust.Origin      `json:"origin"`
	ID          string            `json:"id"`
	Fingerprint trust.Fingerprint `json:"fingerprint"`
	Decision    trust.Decision    `json:"decision"`
}

type v1RecordsAccess struct {
	Provider   provider.Name     `json:"provider"`
	Mode       provider.AuthMode `json:"mode"`
	Configured bool              `json:"configured"`
	Revision   uint64            `json:"revision"`
	AuthState  string            `json:"auth_state"`
}

func v1RecordsInstall(t *testing.T, from string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "profile")
	storageOK(t, filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		dest := filepath.Join(dir, rel)
		if d.IsDir() {
			return errors.Join(os.MkdirAll(dest, 0700), os.Chmod(dest, 0700))
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(dest, data, 0600)
	}))
	return dir
}

func v1RecordsStatePath(t *testing.T, dir string) string {
	t.Helper()
	path, err := activeStatePath(dir)
	storageOK(t, err)
	return path
}

func v1RecordsFirstDiff(a, b []byte) int {
	i := 0
	for i < min(len(a), len(b)) && a[i] == b[i] {
		i++
	}
	return i
}

func v1RecordsProfileFiles(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	storageOK(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		files = append(files, filepath.ToSlash(rel))
		return err
	}))
	return files
}
