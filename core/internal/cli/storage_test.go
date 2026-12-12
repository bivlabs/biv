package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/core/testdata/storagefixture"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/storagemigrate"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

func storageOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func migrationProfile(t *testing.T) string {
	t.Helper()
	d := serveProfile(t)
	for _, p := range []string{"goals/a/events", "queues/events", "processes/events", "recovery/data", "intents.jsonl", "proposal-inbox/events", "threads/reservations.jsonl",
		"reminders/reminders.jsonl"} {
		storageOK(t, os.MkdirAll(filepath.Dir(filepath.Join(d, p)), 0700))
		storageOK(t, os.WriteFile(filepath.Join(d, p), []byte("journal fixture\n"), 0640))
	}
	return d
}

func serveProfile(t *testing.T) string {
	t.Helper()
	d := storagefixture.Threads(t, "../core/testdata")
	storageOK(t, os.Chmod(d, 0700))
	for owner, paths := range map[string][]string{
		"memory":              {"memory.jsonl"},
		"modelroster":         {"models-roster.initialized", "models-roster/state.json", "models-roster/slots.json", "models-roster/default.json"},
		"quota":               {"quota/state.json"},
		"drafts":              {"drafts/7eec9a00e87c0ab16b441b0a555544575ffb93f377f8a044bcddb1c4a7c60cac.json"},
		"skills":              {"skills-catalog.initialized", "skills-catalog/state.json", "skills-catalog/folders.json"},
		"provider/claudecode": {"claude-code/biv-core-route.json"},
		"access":              {"auth-control/auth-state.json"},
		"authflow":            {"auth-logins/logins.json"},
	} {
		for _, p := range paths {
			b, err := os.ReadFile(filepath.Join("..", owner, "testdata/storage", filepath.Base(p)))
			storageOK(t, err)
			storageOK(t, os.MkdirAll(filepath.Dir(filepath.Join(d, p)), 0700))
			storageOK(t, os.WriteFile(filepath.Join(d, p), b, 0600))
		}
	}
	return d
}

type storageFile struct {
	Mode fs.FileMode
	Time time.Time
	Hash [32]byte
}

func inventoryFiles(t *testing.T, dir string) map[string]storageFile {
	t.Helper()
	m := map[string]storageFile{}
	storageOK(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		st, e := d.Info()
		if e != nil {
			return e
		}
		entry := storageFile{Mode: st.Mode(), Time: st.ModTime()}
		if st.Mode().IsRegular() {
			b, e := os.ReadFile(p)
			if e != nil {
				return e
			}
			entry.Hash = sha256.Sum256(b)
		}
		rel, e := filepath.Rel(dir, p)
		m[rel] = entry
		return e
	}))
	return m
}

func callStorage(t *testing.T, d string, args ...string) (string, error) {
	t.Helper()
	var output bytes.Buffer
	err := Run(t.Context(), append([]string{"--data-dir", d, "storage"}, args...), Streams{Out: &output, Err: &output})
	return output.String(), err
}

func TestStorageRehearsalAndVerification(t *testing.T) {
	d := migrationProfile(t)
	b := filepath.Join(t.TempDir(), "backup")
	before := inventoryFiles(t, d)
	out, err := callStorage(t, d, "migrate", "--dry-run", "--backup-dir", b)
	storageOK(t, err)
	if !strings.Contains(out, `"legacy_bytes":6814`) || !reflect.DeepEqual(before, inventoryFiles(t, d)) {
		t.Fatal("dry-run changed profile or missed fixture sources", out)
	}
	if _, err = os.Lstat(b); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("dry-run created backup", err)
	}
	var forbidden = map[string]os.FileInfo{}
	for _, p := range []string{"control/operator.root", "credentials/record", "master.key", "delivered-tokens.json", "browser/data", "editors/data", "images/data", "policies/data", "language-servers/data", "auth-control/auth.key", "threads/unrelated"} {
		path := filepath.Join(d, p)
		storageOK(t, os.MkdirAll(filepath.Dir(path), 0700))
		storageOK(t, os.WriteFile(path, []byte("excluded"), 0600))
		storageOK(t, os.Chtimes(path, time.Unix(86400, 0), time.Unix(172800, 0)))
		st, err := os.Stat(path)
		storageOK(t, err)
		forbidden[p] = st
	}
	out, err = callStorage(t, d, "migrate", "--backup-dir", b)
	storageOK(t, err)
	p, present, err := storagemigrate.ReadPointer(d)
	storageOK(t, err)
	if !present {
		t.Fatal("no published pointer")
	}
	backup := filepath.Join(b, p.Generation)
	for rel, st := range forbidden {
		now, err := os.Stat(filepath.Join(d, rel))
		storageOK(t, err)
		if !reflect.DeepEqual(now.Sys(), st.Sys()) {
			t.Fatalf("excluded %s accessed or changed", rel)
		}
		if _, err = os.Lstat(filepath.Join(backup, rel)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("unexpected backup entry", rel, err)
		}
	}
	manifest, err := os.ReadFile(filepath.Join(backup, "manifest.json"))
	storageOK(t, err)
	if p.ManifestSHA256 != fmt.Sprintf("%x", sha256.Sum256(manifest)) {
		t.Fatal("pointer does not identify backup")
	}
	for rel, f := range before {
		if !f.Mode.IsRegular() {
			continue
		}
		path := filepath.Join(backup, rel)
		data, err := os.ReadFile(path)
		storageOK(t, err)
		st, err := os.Stat(path)
		storageOK(t, err)
		if sha256.Sum256(data) != f.Hash || st.Mode() != f.Mode {
			t.Fatal("backup bytes/mode differ:", rel)
		}
	}
	active := inventoryFiles(t, d)
	status, err := callStorage(t, d, "status")
	storageOK(t, err)
	v, err := callStorage(t, d, "verify")
	storageOK(t, err)
	if !strings.Contains(status, p.Generation) || !strings.Contains(v, `"legacy":"matches"`) || !strings.Contains(v, "legacy unchanged since migration") {
		t.Fatal(status, v)
	}
	r := filepath.Join(t.TempDir(), "restored")
	result, err := callStorage(t, d, "restore-rehearsal", "--backup-dir", backup, "--into", r)
	storageOK(t, err)
	if !strings.Contains(result, `"pass"`) {
		t.Fatal(result)
	}
	if _, err = os.Stat(filepath.Join(r, "storage-rehearsal.sqlite")); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(active, inventoryFiles(t, d)) {
		t.Fatal("status, verify or rehearsal modified active profile")
	}
	raw, err := os.ReadFile(filepath.Join(d, "auth-control/auth-state.json"))
	storageOK(t, err)
	var envelope struct {
		Key string `json:"key"`
	}
	storageOK(t, json.Unmarshal(raw, &envelope))
	if envelope.Key == "" {
		t.Fatal("fixture needs signing key redaction witness")
	}
	if strings.Contains(out+status+v+result, envelope.Key) {
		t.Fatal("printed signing key")
	}
	storageOK(t, os.WriteFile(filepath.Join(backup, "intents.jsonl"), []byte("tampered\n"), 0640))
	result, err = callStorage(t, d, "restore-rehearsal", "--backup-dir", backup, "--into", filepath.Join(t.TempDir(), "bad"))
	if err == nil || !strings.Contains(result, `"fail"`) {
		t.Fatal("accepted tampered journal", result, err)
	}
	storageOK(t, os.Remove(filepath.Join(d, "memory.jsonl")))
	result, err = callStorage(t, d, "verify")
	storageOK(t, err)
	if !strings.Contains(result, `"Source":"memory"`) || !strings.Contains(result, `"legacy":"differs"`) {
		t.Fatal("missing legacy difference", result, err)
	}
}

func TestStorageInterruptedMigration(t *testing.T) {
	for _, step := range []string{"a", "b", "c", "d", "e", "f"} {
		t.Run(step, func(t *testing.T) {
			d := migrationProfile(t)
			before := inventoryFiles(t, d)
			stop := errors.New("injected interruption")
			cmd := storageCommand{command: command{directory: d, io: Streams{Out: io.Discard, Err: io.Discard}}, after: func(s string) error {
				if s == step {
					return stop
				}
				return nil
			}}
			err := cmd.run(t.Context(), []string{"migrate", "--backup-dir", filepath.Join(t.TempDir(), "backup")})
			if !errors.Is(err, stop) {
				t.Fatalf("wrong failure: %v", err)
			}
			if _, err = os.Lstat(filepath.Join(d, "storage-format")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("pointer visible", err)
			}
			after := inventoryFiles(t, d)
			for path, v := range before {
				if path != "." && v != after[path] {
					t.Fatal("original changed", path)
				}
			}
			status, err := callStorage(t, d, "status")
			storageOK(t, err)
			var l layout
			storageOK(t, json.Unmarshal([]byte(status), &l))
			if (len(l.Stages) == 1) != (step == "c" || step == "d") || (len(l.Inactive) == 1) != (step == "e" || step == "f") {
				t.Fatal("unexpected leftovers", status)
			}
			_, err = callStorage(t, d, "migrate", "--backup-dir", filepath.Join(t.TempDir(), "backup"))
			storageOK(t, err)
			status, err = callStorage(t, d, "status")
			storageOK(t, err)
			if !strings.Contains(status, `"stages":[]`) {
				t.Fatal("stale stage not removed", status)
			}
			_, err = callStorage(t, d, "verify")
			storageOK(t, err)
		})
	}
}

func TestStorageSourceChangedBeforePublish(t *testing.T) {
	d := migrationProfile(t)
	cmd := storageCommand{command: command{directory: d, io: Streams{Out: io.Discard, Err: io.Discard}}, after: func(s string) error {
		if s == "c" {
			return os.WriteFile(filepath.Join(d, "intents.jsonl"), []byte("changed"), 0640)
		}
		return nil
	}}
	err := cmd.run(t.Context(), []string{"migrate", "--backup-dir", filepath.Join(t.TempDir(), "backup")})
	if err == nil || !strings.Contains(err.Error(), "differs from manifest") {
		t.Fatalf("accepted changed journal: %v", err)
	}
	l, err := storageLayout(d, "")
	storageOK(t, err)
	if len(l.Stages) != 1 || len(l.Inactive) != 0 {
		t.Fatal("stage already renamed", l)
	}
	if _, err = os.Lstat(filepath.Join(d, "storage-format")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("pointer visible", err)
	}
}

func TestStorageUnsafeDestinations(t *testing.T) {
	d := migrationProfile(t)
	parent := t.TempDir()
	link := filepath.Join(parent, "link")
	storageOK(t, os.Symlink(t.TempDir(), link))
	alias := filepath.Join(parent, "alias")
	storageOK(t, os.Symlink(d, alias))
	notEmpty := t.TempDir()
	storageOK(t, os.Chmod(notEmpty, 0700))
	storageOK(t, os.WriteFile(filepath.Join(notEmpty, "keep"), nil, 0600))
	public := t.TempDir()
	storageOK(t, os.Chmod(public, 0755))
	for _, b := range []string{"relative", filepath.Join(d, "backup"), link, filepath.Join(alias, "backup"), notEmpty, public} {
		if _, err := callStorage(t, d, "migrate", "--backup-dir", b); err == nil {
			t.Errorf("accepted backup-dir %s", b)
		}
	}
	journal := filepath.Join(d, "runs", "escape")
	storageOK(t, os.Symlink(notEmpty, journal))
	if _, err := callStorage(t, d, "migrate", "--backup-dir", filepath.Join(t.TempDir(), "backup")); err == nil || !strings.Contains(err.Error(), "link or special file") {
		t.Fatal("followed journal link")
	}
}

func TestStorageLockRefusal(t *testing.T) {
	const key = "BIV_STORAGE_LOCK_TEST_DIR"
	if d := os.Getenv(key); d != "" {
		release, err := server.LockInstance(d)
		storageOK(t, err)
		_, err = fmt.Fprintln(os.Stdout, "locked")
		storageOK(t, err)
		_, err = io.Copy(io.Discard, os.Stdin)
		storageOK(t, err)
		storageOK(t, release())
		return
	}
	d := migrationProfile(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestStorageLockRefusal$")
	child.Env = append(os.Environ(), key+"="+d)
	in, err := child.StdinPipe()
	storageOK(t, err)
	out, err := child.StdoutPipe()
	storageOK(t, err)
	storageOK(t, child.Start())
	defer func() {
		if err := errors.Join(in.Close(), child.Wait()); err != nil {
			t.Error(err)
		}
	}()
	var ready string
	_, err = fmt.Fscanln(out, &ready)
	storageOK(t, err)
	if ready != "locked" {
		t.Fatal("child not ready")
	}
	for _, args := range [][]string{{"status"}, {"disable"}, {"enable", "--accept-terms", "/usr/bin/false"}} {
		err := Run(t.Context(), append([]string{"--data-dir", d, "claude-code"}, args...), Streams{Out: io.Discard, Err: io.Discard})
		if err == nil {
			t.Fatal("offline route command bypassed instance lock", args)
		}
	}
	for _, args := range [][]string{{"migrate", "--backup-dir", t.TempDir()}, {"migrate", "--dry-run"}, {"rebuild-index"}, {"verify"}} {
		if _, err := callStorage(t, d, args...); err == nil || !strings.Contains(err.Error(), "core") {
			t.Fatal("did not refuse engine", args, err)
		}
	}
}

func TestStorageFirstUseLockExclusion(t *testing.T) {
	d := t.TempDir()
	storageOK(t, os.Chmod(d, 0700))
	release, err := storageLocks(t.Context(), d, true)
	storageOK(t, err)
	if r, err := server.LockInstance(d); err == nil {
		r()
		t.Fatal("first engine bypassed dry-run")
	}
	if f, err := preparationLock(t.Context(), d); err == nil {
		f.Close()
		t.Fatal("first preparation bypassed dry-run")
	}
	storageOK(t, release())
	entries, err := os.ReadDir(d)
	storageOK(t, err)
	if len(entries) != 0 {
		t.Fatal("lock probe created files", entries)
	}
	f, err := preparationLock(t.Context(), d)
	storageOK(t, err)
	defer f.Close()
	if _, err := callStorage(t, d, "migrate", "--dry-run"); err == nil || !strings.Contains(err.Error(), "prepare.lock") {
		t.Fatal("did not refuse preparation", err)
	}
}

func TestStorageVerifyIncludesUncheckpointedPages(t *testing.T) {
	d := migrationProfile(t)
	_, err := callStorage(t, d, "migrate", "--backup-dir", filepath.Join(t.TempDir(), "b"))
	storageOK(t, err)
	p, _, err := storagemigrate.ReadPointer(d)
	storageOK(t, err)
	dir := filepath.Join(d, "storage", p.Generation)
	db, err := sqlite.Open(t.Context(), filepath.Join(dir, "state.sqlite"), sqlite.Options{})
	storageOK(t, err)
	defer func() { storageOK(t, db.Close()) }()
	storageOK(t, db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE roster_model SET model='changed' WHERE model='zeta'`)
		return err
	}))
	before := inventoryFiles(t, dir)
	v, err := callStorage(t, d, "verify")
	storageOK(t, err)
	if !strings.Contains(v, `"Source":"modelroster"`) || !strings.Contains(v, `"legacy":"differs"`) {
		t.Fatal("ignored WAL change", v, err)
	}
	if !reflect.DeepEqual(before, inventoryFiles(t, dir)) {
		t.Fatal("verification modified active WAL generation")
	}
}

func TestStorageVerifyAfterMemoryWrite(t *testing.T) {
	for _, tc := range []struct{ name, legacy string }{{"fresh", "none"}, {"migrated", "differs"}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			var dir string
			if tc.name == "migrated" {
				dir = serveProfile(t)
				activateProfile(t, dir)
			} else {
				dir = t.TempDir()
				storageOK(t, os.Chmod(dir, 0700))
			}
			func() {
				release, err := server.LockInstance(dir)
				storageOK(t, err)
				defer func() { storageOK(t, release()) }()
				path, err := resolveRuntimeStorage(ctx, dir)
				storageOK(t, err)
				db, err := openActiveDB(ctx, path)
				storageOK(t, err)
				defer func() { storageOK(t, db.Close()) }()
				ledger, err := memory.OpenSQL(ctx, db)
				storageOK(t, err)
				_, err = ledger.Apply(ctx, memory.Change{Key: memory.Key{Scope: "user", ID: "new"},
					RequestID: "new", Content: "SQL only"}, memory.Origin{Kind: "operator"})
				storageOK(t, err)
			}()

			before := inventoryFiles(t, dir)
			out, err := callStorage(t, dir, "verify")
			storageOK(t, err)
			var report struct {
				Integrity, Legacy string
				Count             int
				Diff              []storagemigrate.Change
			}
			storageOK(t, json.Unmarshal([]byte(out), &report))
			if report.Integrity != "ok" || report.Legacy != tc.legacy || report.Count != len(report.Diff) ||
				(report.Count > 0) != (tc.legacy == "differs") || (tc.name == "migrated" && !strings.Contains(out, `"Source":"memory"`)) {
				t.Fatal(out)
			}
			if !reflect.DeepEqual(before, inventoryFiles(t, dir)) {
				t.Fatal("verify changed profile")
			}
		})
	}
}

func TestStorageVerifyRejectsDamagedGeneration(t *testing.T) {
	for _, problem := range []string{"truncated", "missing access signing envelope", "SQL store unreadable", "newer schema"} {
		t.Run(problem, func(t *testing.T) {
			dir := serveProfile(t)
			path := activateProfile(t, dir)
			switch problem {
			case "truncated":
				storageOK(t, os.Truncate(path, 0))
			case "missing access signing envelope":
				storageOK(t, os.Remove(filepath.Join(dir, access.ProfileFile)))
			default:
				db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
				storageOK(t, err)
				stmt := "DROP TABLE roster_model"
				if problem == "newer schema" {
					stmt = "INSERT INTO schema_migrations_memory VALUES(99, x'00', '')"
				}
				storageOK(t, db.Write(t.Context(), func(tx *sql.Tx) error { _, err := tx.Exec(stmt); return err }))
				storageOK(t, db.Close())
			}
			before := inventoryFiles(t, dir)
			out, err := callStorage(t, dir, "verify")
			if err == nil || !strings.Contains(err.Error(), problem) {
				t.Fatalf("verify: got %v, want %q; output %s", err, problem, out)
			}
			if !reflect.DeepEqual(before, inventoryFiles(t, dir)) {
				t.Fatal("verify repaired damaged generation")
			}
		})
	}
}

func TestStorageRebuildRetainsOrphanSidecars(t *testing.T) {
	d := t.TempDir()
	storageOK(t, os.Chmod(d, 0700))
	index := filepath.Join(d, "index")
	storageOK(t, os.Mkdir(index, 0700))
	path := filepath.Join(index, "index.sqlite-wal")
	storageOK(t, os.WriteFile(path, []byte("orphaned WAL"), 0600))
	result, err := callStorage(t, d, "rebuild-index")
	storageOK(t, err)
	var receipt struct {
		Moved []string `json:"moved"`
	}
	storageOK(t, json.Unmarshal([]byte(result), &receipt))
	if len(receipt.Moved) != 1 || !strings.HasPrefix(receipt.Moved[0], filepath.Join(index, "index.sqlite.bad-")) {
		t.Fatal(result)
	}
	data, err := os.ReadFile(receipt.Moved[0])
	storageOK(t, err)
	if string(data) != "orphaned WAL" {
		t.Fatal("archive bytes changed")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("left live WAL", err)
	}
}
