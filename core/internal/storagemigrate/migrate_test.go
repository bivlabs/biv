package storagemigrate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/authflow"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/skills"
	"github.com/bivlabs/biv/core/internal/store/legacyio"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

const draftFile = "7eec9a00e87c0ab16b441b0a555544575ffb93f377f8a044bcddb1c4a7c60cac.json"

var fixtures = [][]string{{"memory.jsonl"}, {"models-roster.initialized", "models-roster/state.json", "models-roster/slots.json", "models-roster/default.json"}, {"quota/state.json"}, {"drafts/" + draftFile}, {"skills-catalog.initialized", "skills-catalog/state.json", "skills-catalog/folders.json"}, {"claude-code/biv-core-route.json"}, {"auth-control/auth-state.json"}, {"auth-logins/logins.json"}}
var fixtureDirs = []string{"memory", "modelroster", "quota", "drafts", "skills", "provider/claudecode", "access", "authflow"}

func install(t *testing.T, root string, i int) {
	t.Helper()
	for _, p := range fixtures[i] {
		b, err := os.ReadFile(filepath.Join("..", fixtureDirs[i], "testdata/storage", filepath.Base(p)))
		storagecheck.OK(t, err)
		dst := filepath.Join(root, p)
		storagecheck.OK(t, os.MkdirAll(filepath.Dir(dst), 0700))
		storagecheck.OK(t, os.WriteFile(dst, b, 0600))
	}
}

type original struct {
	Mode os.FileMode
	Time time.Time
	Hash [32]byte
	Size int64
}

func originals(t *testing.T, dir string) map[string]original {
	t.Helper()
	m := map[string]original{}
	storagecheck.OK(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		st, e := d.Info()
		if e != nil {
			return e
		}
		s := original{Mode: st.Mode(), Time: st.ModTime(), Size: st.Size()}
		if !d.IsDir() {
			b, e := os.ReadFile(p)
			if e != nil {
				return e
			}
			s.Hash = sha256.Sum256(b)
		}
		rel, e := filepath.Rel(dir, p)
		m[rel] = s
		return e
	}))
	return m
}

func changes(t *testing.T, db *sqlite.DB) int64 {
	t.Helper()
	var n int64
	storagecheck.OK(t, db.Write(t.Context(), func(tx *sql.Tx) error { return tx.QueryRow(`SELECT total_changes()`).Scan(&n) }))
	return n
}

func TestOriginalsAndReplay(t *testing.T) {
	dir := t.TempDir()
	for i := range inventory {
		install(t, dir, i)
	}
	p := filepath.Join(dir, "memory.jsonl")
	b, err := os.ReadFile(p)
	storagecheck.OK(t, err)
	offset := int64(len(b))
	storagecheck.OK(t, os.WriteFile(p, append(b, []byte(`{"revision":`)...), 0600))
	before := originals(t, dir)
	check := func() {
		t.Helper()
		if !reflect.DeepEqual(before, originals(t, dir)) {
			t.Fatal("source bytes, mode, mtime or inventory changed")
		}
	}
	for _, s := range inventory {
		_, _, _, err := s.read(legacyio.Named(filepath.Join(dir, s.path)))
		storagecheck.OK(t, err)
		check()
	}
	r, err := Plan(dir)
	storagecheck.OK(t, err)
	check()
	if len(r.Sources) != 8 || len(r.Warnings) != 1 || len(r.Blocking) != 0 || r.Sources[0].TornTail == nil || *r.Sources[0].TornTail != offset {
		t.Fatalf("plan: %+v", r)
	}
	var total int64
	files := 0
	seen := map[string]bool{}
	for _, s := range r.Sources {
		if s.Missing || len(s.Counts) == 0 {
			t.Fatal(s)
		}
		for _, f := range s.Files {
			st := before[f.Path]
			if f.Size != st.Size || f.SHA256 != fmt.Sprintf("%x", st.Hash) || seen[f.Path] {
				t.Fatalf("wrong inventory: %+v", f)
			}
			seen[f.Path] = true
			files++
			total += f.Size
		}
	}
	if files != 13 || total != r.TotalBytes {
		t.Fatalf("files=%d bytes=%d report=%d", files, total, r.TotalBytes)
	}
	dbPath := filepath.Join(t.TempDir(), "staging.db")
	db := storagecheck.Database(t, dbPath)
	_, err = Import(t.Context(), dir, db)
	storagecheck.OK(t, err)
	n := changes(t, db)
	_, err = Import(t.Context(), dir, db)
	storagecheck.OK(t, err)
	if changes(t, db) != n {
		t.Fatal("second import executed row mutations")
	}
	d, err := Compare(t.Context(), dir, db)
	storagecheck.OK(t, err)
	if len(d.Changes) != 0 {
		t.Fatal(d)
	}
	storagecheck.CheckAuthSecrets(t, dbPath)
	check()
	t.Logf("%d stores, %d files, %d bytes, torn tail at byte %d", len(r.Sources), files, total, offset)
}

func TestOwnerConflictAndDiff(t *testing.T) {
	cases := []struct {
		sql, field string
		conflict   error
	}{
		{`UPDATE memory_receipt SET rev=rev+1 WHERE rowid=(SELECT min(rowid) FROM memory_receipt)`, ".rev", memory.ErrImportConflict},
		{`UPDATE roster_model SET model='changed' WHERE model='zeta'`, "openai", modelroster.ErrImportConflict},
		{`UPDATE quota_window SET used_percent=11 WHERE used_percent=10`, "used_percent", quota.ErrImportConflict},
		{`UPDATE drafts_receipts SET digest='changed' WHERE request_id='first'`, "digest", drafts.ErrImportConflict},
		{`UPDATE skills_catalog SET body=replace(body,'declined','allowed') WHERE name='folders'`, "folders", skills.ErrImportConflict},
		{`UPDATE claudecode_setting SET executable='/different'`, "executable", claudecode.ErrImportConflict},
		{`UPDATE access_route SET managed=1-managed WHERE rowid=(SELECT min(rowid) FROM access_route)`, "managed", access.ErrImportConflict},
		{`UPDATE authflow_login SET request_id='other'`, "request_id", authflow.ErrImportConflict},
	}
	for i, tc := range cases {
		t.Run(inventory[i].name, func(t *testing.T) {
			dir := t.TempDir()
			install(t, dir, i)
			db := storagecheck.Database(t, filepath.Join(t.TempDir(), "staging.db"))
			ctx := t.Context()
			_, err := Import(ctx, dir, db)
			storagecheck.OK(t, err)
			storagecheck.OK(t, db.Write(ctx, func(tx *sql.Tx) error { _, e := tx.ExecContext(ctx, tc.sql); return e }))
			d, err := Compare(ctx, dir, db)
			storagecheck.OK(t, err)
			found := false
			for _, v := range d.Changes {
				if v.Source != inventory[i].name {
					t.Fatal(v)
				}
				if strings.Contains(v.Path, tc.field) {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected changed %s: %+v", tc.field, d)
			}
			_, err = Import(ctx, dir, db)
			if !errors.Is(err, tc.conflict) {
				t.Fatalf("conflict: %v", err)
			}
			after, err := Compare(ctx, dir, db)
			storagecheck.OK(t, err)
			if !reflect.DeepEqual(d, after) {
				t.Fatalf("import replaced divergent data: %+v", after)
			}
		})
	}
}

func TestPartialProfileIgnoresSecretPaths(t *testing.T) {
	dir := t.TempDir()
	install(t, dir, 2)
	for _, p := range []string{"credentials/credential", "control/owner", "master.key", "auth-control/auth.key", "auth-control/.auth-lock"} {
		path := filepath.Join(dir, p)
		storagecheck.OK(t, os.MkdirAll(filepath.Dir(path), 0700))
		storagecheck.OK(t, os.WriteFile(path, []byte("off limits"), 0000))
	}
	db := storagecheck.Database(t, filepath.Join(t.TempDir(), "stage.db"))
	r, err := Import(t.Context(), dir, db)
	storagecheck.OK(t, err)
	for i, s := range r.Sources {
		if s.Missing != (i != 2) {
			t.Fatal(s)
		}
	}
	d, err := Compare(t.Context(), dir, db)
	storagecheck.OK(t, err)
	if len(d.Changes) != 0 {
		t.Fatal(d)
	}
	if _, err := os.Lstat(filepath.Join(dir, "drafts")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing store materialized")
	}
}

func fileRefusal(t *testing.T, i int, dir string) error {
	t.Helper()
	p := filepath.Join(dir, inventory[i].path)
	var err error
	switch i {
	case 0:
		_, _, err = memory.ReadLegacy(p)
	case 1:
		_, _, err = modelroster.ReadLegacy(p)
	case 2:
		_, _, err = quota.ReadLegacy(p)
	case 3:
		_, _, err = drafts.ReadLegacy(p)
	case 4:
		_, _, err = skills.ReadLegacy(p)
	case 5:
		_, _, err = claudecode.ReadLegacy(p)
	case 6:
		_, _, err = access.ReadLegacy(p)
	case 7:
		_, _, err = authflow.ReadLegacy(p)
	}
	return err
}
func sameRefusal(t *testing.T, legacy, file, want error) {
	t.Helper()
	if legacy == nil || file == nil {
		t.Fatalf("legacy: %v; file: %v", legacy, file)
	}
	if want != nil {
		if !errors.Is(legacy, want) || !errors.Is(file, want) {
			t.Fatalf("legacy: %v; file: %v; want: %v", legacy, file, want)
		}
		return
	}
	var syntax *json.SyntaxError
	if errors.As(file, &syntax) {
		if !errors.As(legacy, &syntax) {
			t.Fatalf("not a JSON syntax error: %v", legacy)
		}
		return
	}
	cause := errors.Unwrap(file)
	if cause == nil || !errors.Is(legacy, cause) {
		t.Fatalf("not the file reader's category: %v / %v", legacy, file)
	}
}
func TestReadOnlyRefusals(t *testing.T) {
	categories := []error{nil, modelroster.ErrConfiguration, quota.ErrUnreadable, nil, skills.ErrConfiguration, nil, access.ErrRecoveryRequired, authflow.ErrRecovery}
	for i, s := range inventory {
		t.Run(s.name, func(t *testing.T) {
			dir := t.TempDir()
			install(t, dir, i)
			p := filepath.Join(dir, fixtures[i][0])
			if i == 1 || i == 4 {
				p = filepath.Join(dir, fixtures[i][1])
			}
			storagecheck.OK(t, os.WriteFile(p, []byte("{\n"), 0600))
			before := originals(t, dir)
			r, err := Plan(dir)
			if err == nil || len(r.Blocking) != 1 || categories[i] != nil && !errors.Is(err, categories[i]) {
				t.Fatalf("malformed: %+v %v", r, err)
			}
			if !reflect.DeepEqual(before, originals(t, dir)) {
				t.Fatal("malformed file changed")
			}
			sameRefusal(t, err, fileRefusal(t, i, dir), categories[i])
			storagecheck.OK(t, os.Remove(p))
			storagecheck.OK(t, os.Symlink("missing-target", p))
			r, err = Plan(dir)
			if err == nil || len(r.Blocking) != 1 || r.Sources[i].Missing {
				t.Fatalf("symlink mistaken for missing: %+v %v", r, err)
			}
			symlinkKinds := map[int]error{1: modelroster.ErrConfiguration, 3: drafts.ErrInvalid, 4: skills.ErrConfiguration, 6: access.ErrUnsafeStore, 7: authflow.ErrUnsafeStore}
			if want := symlinkKinds[i]; want != nil {
				sameRefusal(t, err, fileRefusal(t, i, dir), want)
			}
			storagecheck.OK(t, os.Remove(p))
			install(t, dir, i)
			perm := os.FileMode(0000)
			switch i {
			case 0, 3, 6, 7:
				perm = 0644
			default:
				if os.Geteuid() == 0 {
					t.Log("root bypasses DAC; owner has no additional mode check")
					return
				}
			}
			storagecheck.OK(t, os.Chmod(p, perm))
			_, err = Plan(dir)
			if err == nil {
				t.Fatal("permission failure was ignored")
			}
			permissionKinds := []error{memory.ErrInvalid, modelroster.ErrConfiguration, os.ErrPermission, drafts.ErrInvalid, skills.ErrConfiguration, os.ErrPermission, access.ErrUnsafeStore, authflow.ErrUnsafeStore}
			sameRefusal(t, err, fileRefusal(t, i, dir), permissionKinds[i])
		})
	}
}

func TestPlanBlocksBeforeFirstWrite(t *testing.T) {
	dir := t.TempDir()
	install(t, dir, 0)
	install(t, dir, 2)
	p := filepath.Join(dir, "quota/state.json")
	b, err := os.ReadFile(p)
	storagecheck.OK(t, err)
	storagecheck.OK(t, os.WriteFile(p, bytes.Replace(b, []byte(`"version":1`), []byte(`"version":2`), 1), 0600))
	db := storagecheck.Database(t, filepath.Join(t.TempDir(), "stage.db"))
	r, err := Import(context.Background(), dir, db)
	if !errors.Is(err, quota.ErrUnreadable) || len(r.Blocking) != 1 || r.Blocking[0].Source != "quota" {
		t.Fatalf("report: %+v, %v", r, err)
	}
	storagecheck.OK(t, db.Read(t.Context(), func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM sqlite_schema`).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Fatal("invalid plan changed staging database")
		}
		return nil
	}))
}

func TestMissingAndDamagedCatalogs(t *testing.T) {
	for _, i := range []int{1, 4} {
		t.Run(inventory[i].name, func(t *testing.T) {
			dir := t.TempDir()
			r, err := Plan(dir)
			storagecheck.OK(t, err)
			if !r.Sources[i].Missing {
				t.Fatal("never initialized catalog not missing")
			}
			install(t, dir, i)
			marker := filepath.Join(dir, fixtures[i][0])
			storagecheck.OK(t, os.Remove(marker))
			r, err = Plan(dir)
			if !errors.Is(err, os.ErrExist) || r.Sources[i].Missing {
				t.Fatal("orphaned directory not blocked as an existing store")
			}
			install(t, dir, i)
			storagecheck.OK(t, os.RemoveAll(filepath.Join(dir, inventory[i].path)))
			r, err = Plan(dir)
			if err == nil || r.Sources[i].Missing {
				t.Fatal("marker without directory not blocked")
			}
		})
	}
}
func TestPinnedProfileAndDecoySymlinks(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "selected")
	storagecheck.OK(t, os.Mkdir(dir, 0700))
	install(t, dir, 2)
	root, err := legacyio.OpenDir(dir, nil)
	storagecheck.OK(t, err)
	defer root.Close()
	storagecheck.OK(t, os.Rename(dir, dir+".old"))
	storagecheck.OK(t, os.Symlink(t.TempDir(), dir))
	r, _, _, err := inventory[2].read(legacyio.At(root, inventory[2].path))
	storagecheck.OK(t, err)
	if r.Missing || len(r.Files) != 1 {
		t.Fatal("pinned profile followed a replacement")
	}
	if _, err := Plan(dir); err == nil {
		t.Fatal("accepted symlinked profile")
	}
	dir = dir + ".old"
	storagecheck.OK(t, os.Symlink("quota", filepath.Join(dir, "auth-control")))
	r2, err := Plan(dir)
	if !errors.Is(err, access.ErrUnsafeStore) || len(r2.Blocking) != 1 {
		t.Fatal("accepted linked owner directory", err)
	}
}
func TestRawMemoryBytesAndEmptyConflict(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "memory.jsonl")
	storagecheck.OK(t, os.WriteFile(p, nil, 0600))
	ctx := t.Context()
	db := storagecheck.Database(t, filepath.Join(t.TempDir(), "staging.db"))
	_, err := Import(ctx, root, db)
	storagecheck.OK(t, err)
	storagecheck.OK(t, os.Remove(p))
	d, err := Compare(ctx, root, db)
	storagecheck.OK(t, err)
	if len(d.Changes) != 1 || d.Changes[0].Source != "memory" {
		t.Fatal("missing was treated as imported empty", d)
	}
	install(t, root, 0)
	_, err = Import(ctx, root, db)
	if !errors.Is(err, memory.ErrImportConflict) {
		t.Fatal("overwrote imported empty ledger", err)
	}
	b, err := os.ReadFile(p)
	storagecheck.OK(t, err)
	first, _, _ := bytes.Cut(b, []byte{'\n'})
	line := append([]byte("  "), first...)
	line = append(line, ' ', '\t')
	storagecheck.OK(t, os.WriteFile(p, append(append([]byte{}, line...), '\n'), 0600))
	other := storagecheck.Database(t, filepath.Join(t.TempDir(), "stage.db"))
	_, err = Import(ctx, root, other)
	storagecheck.OK(t, err)
	storagecheck.OK(t, other.Read(ctx, func(tx *sql.Tx) error {
		var raw []byte
		if err := tx.QueryRow(`SELECT raw FROM memory_event WHERE rev=1`).Scan(&raw); err != nil {
			return err
		}
		if !bytes.Equal(raw, line) {
			t.Fatal("outer whitespace lost from raw event")
		}
		return nil
	}))
}

func TestUnreadableSQLDoesNotHideOtherChanges(t *testing.T) {
	dir := t.TempDir()
	install(t, dir, 1)
	install(t, dir, 5)
	db := storagecheck.Database(t, filepath.Join(t.TempDir(), "staging.db"))
	_, err := Import(t.Context(), dir, db)
	storagecheck.OK(t, err)
	storagecheck.OK(t, db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE roster_provider SET model_count=model_count+1;UPDATE claudecode_setting SET executable='/changed'`)
		return err
	}))
	d, err := Compare(t.Context(), dir, db)
	if err == nil || len(d.Changes) != 2 || d.Changes[0].Source != "modelroster" || d.Changes[1].Source != "route" {
		t.Fatalf("invalid store hid another difference: %+v, %v", d, err)
	}
}
