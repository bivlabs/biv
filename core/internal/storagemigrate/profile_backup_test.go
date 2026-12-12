package storagemigrate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

var backupFixtureFiles = map[string]string{
	"runs/r1.jsonl":                   "{\"a\":1}\n{\"b\":2}\n{\"par",
	"goals/g1.jsonl":                  "{\"goal\":1}\n",
	"recovery/preserved/runs/x.jsonl": "{\"x\":1}\n",
	"intents.jsonl":                   "{\"i\":1}\n",
	"threads/reservations.jsonl":      "{\"r\":1}\n",
	"reminders/reminders.jsonl":       "{\"m\":1}\n",
	"images/abc.image":                "image-bytes",
	"images/.image-123":               "temporary",
	"evidence-manifests/m1":           "manifest",
	"policies/p1/policy.json":         "{}",
	"ext/mcp.json": `{"mcpServers":{"docs":{"command":"run-docs","args":["--port","8080"],"env":{"DOCS_TOKEN":"typed-1","EMPTY":""}},` +
		`"web":{"url":"https://example.invalid/mcp","headers":{"Authorization":"typed-2"},"bearer_token":"typed-3"}}}`,
	"ext/hooks.json":                       `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"notify-done"}]}]}}`,
	"ext/.mcp.json.tmp-1":                  "temporary",
	"credentials/master.key":               "key",
	"credentials/openai-oauth.credential":  "record",
	"auth-control/auth-state.json":         "envelope",
	"auth-logins/logins.json":              "logins",
	"control/operator.root":                "operator",
	"browser/biv/cookies":                  "site",
	"helper/token":                         "helper",
	"claude-code/biv-core-route.json":      "route",
	"core.log":                             "log",
	"pdfium-cache/c":                       "cache",
	"index/index.sqlite":                   "index",
	"language-servers/x":                   "runner",
	"plugins/p/plugin.json":                "copy",
	"runtimes/node/1/node":                 "runner",
	"editors/e1":                           "draft",
	"memory.jsonl":                         "legacy",
	"storage-format":                       "{}",
	"skills-catalog/state.json":            "legacy",
	"models-roster/state.json":             "legacy",
	"threads/unrelated":                    "not a named journal",
	"reminders/other.jsonl":                "not a named journal",
	"evidence-manifests/.inventory-1":      "temporary",
	"recovery/preserved/runs/.x.jsonl.tmp": "temporary",
}

var backupWantMembers = []string{"evidence-manifests/m1", "ext/hooks.json", "ext/mcp.json", "goals/g1.jsonl",
	"images/abc.image", "intents.jsonl", "policies/p1/policy.json", "recovery/preserved/runs/x.jsonl",
	"reminders/reminders.jsonl", "runs/r1.jsonl", "state.sqlite", "threads/reservations.jsonl"}

type backupFixture struct {
	dir, folder, gen string
	db               *sqlite.DB
}

func backupProfileFixture(t *testing.T) backupFixture {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	gen := NewGeneration()
	genDir := filepath.Join(dir, "storage", gen)
	storagecheck.OK(t, os.MkdirAll(genDir, 0700))
	for _, d := range []string{dir, filepath.Dir(genDir), genDir} {
		storagecheck.OK(t, os.Chmod(d, 0700))
	}
	db, err := sqlite.Open(t.Context(), filepath.Join(genDir, "state.sqlite"), sqlite.Options{})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, db.Close()) })
	storagecheck.OK(t, db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TABLE notes(id INTEGER PRIMARY KEY, body TEXT NOT NULL);
CREATE TABLE pairs(id INTEGER PRIMARY KEY, side TEXT NOT NULL);
CREATE TABLE access_route(route TEXT PRIMARY KEY);
CREATE TABLE authflow_login(login_id TEXT PRIMARY KEY);
INSERT INTO notes(body) VALUES ('one'), ('two');
INSERT INTO access_route VALUES ('openai');
INSERT INTO authflow_login VALUES ('login-1');`)
		return err
	}))
	for p, body := range backupFixtureFiles {
		backupWriteFile(t, filepath.Join(dir, filepath.FromSlash(p)), body)
	}
	return backupFixture{dir: dir, folder: filepath.Join(t.TempDir(), "backups"), gen: gen, db: db}
}

func backupWriteFile(t *testing.T, path, body string) {
	t.Helper()
	storagecheck.OK(t, os.MkdirAll(filepath.Dir(path), 0700))
	storagecheck.OK(t, os.WriteFile(path, []byte(body), 0600))
}

func (f backupFixture) job() ProfileBackup {
	return ProfileBackup{Dir: f.dir, Folder: f.folder, Generation: f.gen, DB: f.db, Schemas: map[string]int{"schema_migrations_memory": 2}}
}

func backupContext(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func backupMembers(t *testing.T, file string) ([]string, map[string][]byte) {
	t.Helper()
	f, err := os.Open(file)
	storagecheck.OK(t, err)
	defer f.Close()
	zr, err := gzip.NewReader(f)
	storagecheck.OK(t, err)
	tr := tar.NewReader(zr)
	var names []string
	bodies := map[string][]byte{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names, bodies
		}
		storagecheck.OK(t, err)
		body, err := io.ReadAll(tr)
		storagecheck.OK(t, err)
		names = append(names, hdr.Name)
		bodies[hdr.Name] = body
	}
}

func backupCount(t *testing.T, state []byte, query string) int {
	t.Helper()
	dir := t.TempDir()
	storagecheck.OK(t, os.Chmod(dir, 0700))
	path := filepath.Join(dir, "state.sqlite")
	storagecheck.OK(t, os.WriteFile(path, state, 0600))
	db, err := sqlite.OpenCheckpointed(t.Context(), path)
	storagecheck.OK(t, err)
	defer func() { storagecheck.OK(t, db.Close()) }()
	storagecheck.OK(t, Integrity(t.Context(), db))
	var n int
	storagecheck.OK(t, db.Read(t.Context(), func(tx *sql.Tx) error { return tx.QueryRow(query).Scan(&n) }))
	return n
}

func TestProfileBackupContents(t *testing.T) {
	f := backupProfileFixture(t)
	res, err := f.job().Run(backupContext(t))
	storagecheck.OK(t, err)
	if st, err := os.Lstat(res.File); err != nil || st.Mode() != 0600 {
		t.Fatalf("archive mode: %v %v", st, err)
	}
	if st, err := os.Lstat(f.folder); err != nil || st.Mode() != os.ModeDir|0700 {
		t.Fatalf("folder mode: %v %v", st, err)
	}
	if names, err := os.ReadDir(f.folder); err != nil || len(names) != 1 || names[0].Name() != filepath.Base(res.File) {
		t.Fatalf("folder holds more than the archive: %v %v", names, err)
	}
	raw, err := os.ReadFile(res.File)
	storagecheck.OK(t, err)
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != res.SHA256 {
		t.Fatal("reported archive digest differs")
	}
	names, bodies := backupMembers(t, res.File)
	if names[0] != backupManifestName {
		t.Fatalf("first member %q", names[0])
	}
	var m ProfileManifest
	storagecheck.OK(t, json.Unmarshal(bodies[backupManifestName], &m))
	if !slices.Equal(names[1:], backupWantMembers) || len(m.Entries) != len(backupWantMembers) {
		t.Fatalf("members %v", names)
	}
	for i, e := range m.Entries {
		sum := sha256.Sum256(bodies[e.Path])
		if e.Path != names[i+1] || e.Size != int64(len(bodies[e.Path])) || e.SHA256 != hex.EncodeToString(sum[:]) || e.Mode != 0600 {
			t.Fatalf("manifest entry %+v", e)
		}
	}
	if m.Format != ProfileBackupFormat || m.Generation != f.gen || !reflect.DeepEqual(m.Schemas, f.job().Schemas) ||
		res.Entries != len(m.Entries) || res.Generation != f.gen || res.Bytes != (Manifest{Entries: m.Entries}).Bytes() {
		t.Fatalf("manifest header %+v result %+v", m, res)
	}
	if got := string(bodies["runs/r1.jsonl"]); got != "{\"a\":1}\n{\"b\":2}\n" {
		t.Fatalf("record log not cut at its last record: %q", got)
	}
	if res.ClearedSecrets != 3 || m.ClearedSecrets != 3 {
		t.Fatalf("cleared %d/%d", res.ClearedSecrets, m.ClearedSecrets)
	}
	var mcp struct {
		Servers map[string]map[string]any `json:"mcpServers"`
	}
	storagecheck.OK(t, json.Unmarshal(bodies["ext/mcp.json"], &mcp))
	docs, web := mcp.Servers["docs"], mcp.Servers["web"]
	if !reflect.DeepEqual(docs["env"], map[string]any{"DOCS_TOKEN": "", "EMPTY": ""}) || docs["command"] != "run-docs" ||
		!reflect.DeepEqual(docs["args"], []any{"--port", "8080"}) || !reflect.DeepEqual(web["headers"], map[string]any{"Authorization": ""}) ||
		web["bearer_token"] != "" || web["url"] != "https://example.invalid/mcp" {
		t.Fatalf("extension settings copy: %s", bodies["ext/mcp.json"])
	}
	if !bytes.Contains(bodies["ext/hooks.json"], []byte(`"command": "notify-done"`)) {
		t.Fatalf("hooks copy: %s", bodies["ext/hooks.json"])
	}
	state := bodies[backupStateName]
	if backupCount(t, state, `SELECT count(*) FROM notes`) != 2 || backupCount(t, state, `SELECT count(*) FROM access_route`) != 0 ||
		backupCount(t, state, `SELECT count(*) FROM authflow_login`) != 0 {
		t.Fatal("snapshot rows")
	}
	if _, err := CheckBackup(res.File); err != nil {
		t.Fatal(err)
	}
}

func TestProfileBackupSecretNames(t *testing.T) {
	cleared := []string{"private_key", "accessKey", "authToken", "X-Api-Key", "ssh_key", "client_credentials", "Authorization",
		"headers", "Cookie", "passwd", "APIKey", "bearer_token", "api_key", "auth", "secret2", "credential"}
	kept := []string{"author", "keyboard", "monkey", "tokenizer", "authority", "url", "command", "args", "cwd"}
	in := map[string]string{}
	for _, k := range append(slices.Clone(cleared), kept...) {
		in[k] = "typed"
	}
	data, err := json.Marshal(in)
	storagecheck.OK(t, err)
	out, n, err := clearTypedSecrets(data)
	storagecheck.OK(t, err)
	var got map[string]string
	storagecheck.OK(t, json.Unmarshal(out, &got))
	for _, k := range cleared {
		if got[k] != "" {
			t.Errorf("%s kept its value", k)
		}
	}
	for _, k := range kept {
		if got[k] != "typed" {
			t.Errorf("%s was cleared", k)
		}
	}
	if n != len(cleared) {
		t.Errorf("cleared %d, want %d", n, len(cleared))
	}
}

func TestProfileBackupFolderRules(t *testing.T) {
	refused := func(t *testing.T, f backupFixture) {
		t.Helper()
		if _, err := f.job().Run(backupContext(t)); err == nil {
			t.Fatal("backup accepted")
		}
	}
	t.Run("inside profile", func(t *testing.T) {
		f := backupProfileFixture(t)
		f.folder = filepath.Join(f.dir, "backups")
		refused(t, f)
		if _, err := os.Lstat(f.folder); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("folder created inside the profile")
		}
	})
	t.Run("open folder", func(t *testing.T) {
		f := backupProfileFixture(t)
		storagecheck.OK(t, os.Mkdir(f.folder, 0700))
		storagecheck.OK(t, os.Chmod(f.folder, 0755))
		refused(t, f)
	})
	t.Run("linked folder", func(t *testing.T) {
		f := backupProfileFixture(t)
		storagecheck.OK(t, os.Symlink(t.TempDir(), f.folder))
		refused(t, f)
	})
	t.Run("link in a journal tree", func(t *testing.T) {
		f := backupProfileFixture(t)
		storagecheck.OK(t, os.Symlink(filepath.Join(f.dir, "core.log"), filepath.Join(f.dir, "runs", "linked.jsonl")))
		refused(t, f)
	})
	t.Run("settings that cannot be cleared", func(t *testing.T) {
		f := backupProfileFixture(t)
		backupWriteFile(t, filepath.Join(f.dir, "ext", "mcp.json"), `{"mcpServers":`)
		refused(t, f)
		if names, err := os.ReadDir(f.folder); err != nil || len(names) != 0 {
			t.Fatalf("folder after refusal: %v %v", names, err)
		}
	})
	t.Run("earlier backups stay", func(t *testing.T) {
		f := backupProfileFixture(t)
		storagecheck.OK(t, os.Mkdir(f.folder, 0700))
		backupWriteFile(t, filepath.Join(f.folder, "earlier.tar.gz"), "earlier")
		_, err := f.job().Run(backupContext(t))
		storagecheck.OK(t, err)
		if names, err := os.ReadDir(f.folder); err != nil || len(names) != 2 {
			t.Fatalf("folder: %v %v", names, err)
		}
	})
	t.Run("name collision", func(t *testing.T) {
		stage, folder := t.TempDir(), t.TempDir()
		backupWriteFile(t, filepath.Join(stage, "a"), "x")
		entries, err := stagedEntries(stage)
		storagecheck.OK(t, err)
		m := ProfileManifest{Format: ProfileBackupFormat, Created: time.Now().UTC().Format(time.RFC3339), Entries: entries}
		backupWriteFile(t, filepath.Join(folder, "taken.tar.gz"), "keep")
		if _, err := writeArchive(folder, "taken.tar.gz", stage, m); !errors.Is(err, fs.ErrExist) {
			t.Fatalf("collision: %v", err)
		}
		if b, err := os.ReadFile(filepath.Join(folder, "taken.tar.gz")); err != nil || string(b) != "keep" {
			t.Fatal("existing file replaced")
		}
		if names, err := os.ReadDir(folder); err != nil || len(names) != 1 {
			t.Fatalf("partial left behind: %v %v", names, err)
		}
	})
}

func TestProfileBackupSnapshotPoint(t *testing.T) {
	f := backupProfileFixture(t)
	ctx := backupContext(t)
	job := f.job()
	job.afterSnapshot = func() {
		storagecheck.OK(t, f.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec(`INSERT INTO notes(body) VALUES ('after')`)
			return err
		}))
		journal, err := os.OpenFile(filepath.Join(f.dir, "runs", "r1.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
		storagecheck.OK(t, err)
		_, err = journal.WriteString("\":3}\n{\"half")
		storagecheck.OK(t, errors.Join(err, journal.Close()))
	}
	res, err := job.Run(ctx)
	storagecheck.OK(t, err)
	_, bodies := backupMembers(t, res.File)
	if n := backupCount(t, bodies[backupStateName], `SELECT count(*) FROM notes`); n != 2 {
		t.Fatalf("snapshot holds %d notes, want the 2 before it", n)
	}
	if got := string(bodies["runs/r1.jsonl"]); got != "{\"a\":1}\n{\"b\":2}\n{\"par\":3}\n" {
		t.Fatalf("journal copy %q", got)
	}
}

func TestProfileBackupConcurrentWriter(t *testing.T) {
	f := backupProfileFixture(t)
	ctx := backupContext(t)
	stop, done, first := make(chan struct{}), make(chan error, 1), make(chan struct{})
	var commits atomic.Int64
	go func() {
		for {
			select {
			case <-stop:
				done <- nil
				return
			default:
			}
			err := f.db.Write(ctx, func(tx *sql.Tx) error {
				_, err := tx.Exec(`INSERT INTO pairs(side) VALUES ('left'); INSERT INTO pairs(side) VALUES ('right')`)
				return err
			})
			if err != nil {
				done <- err
				return
			}
			if commits.Add(1) == 1 {
				close(first)
			}
		}
	}()
	select {
	case <-first:
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	before := commits.Load()
	res, err := f.job().Run(ctx)
	close(stop)
	storagecheck.OK(t, errors.Join(err, <-done))
	_, bodies := backupMembers(t, res.File)
	state := bodies[backupStateName]
	left := backupCount(t, state, `SELECT count(*) FROM pairs WHERE side='left'`)
	right := backupCount(t, state, `SELECT count(*) FROM pairs WHERE side='right'`)
	if left != right || int64(left) < before {
		t.Fatalf("snapshot pairs %d/%d, %d committed before the backup", left, right, before)
	}
}

func TestCheckBackupRejectsDamage(t *testing.T) {
	f := backupProfileFixture(t)
	res, err := f.job().Run(backupContext(t))
	storagecheck.OK(t, err)
	extra := func(t *testing.T, tw *tar.Writer) {
		storagecheck.OK(t, tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "extra", Mode: 0600, Size: 1}))
		_, err := tw.Write([]byte("x"))
		storagecheck.OK(t, err)
	}
	rewrite := func(t *testing.T, trailing bool, change func(*tar.Writer, *tar.Header, []byte) []byte) string {
		t.Helper()
		src, err := os.Open(res.File)
		storagecheck.OK(t, err)
		defer src.Close()
		zr, err := gzip.NewReader(src)
		storagecheck.OK(t, err)
		tr := tar.NewReader(zr)
		var out bytes.Buffer
		zw := gzip.NewWriter(&out)
		tw := tar.NewWriter(zw)
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			storagecheck.OK(t, err)
			body, err := io.ReadAll(tr)
			storagecheck.OK(t, err)
			body = change(tw, hdr, body)
			hdr.Size = int64(len(body))
			storagecheck.OK(t, tw.WriteHeader(hdr))
			_, err = tw.Write(body)
			storagecheck.OK(t, err)
		}
		if trailing {
			extra(t, tw)
		}
		storagecheck.OK(t, errors.Join(tw.Close(), zw.Close()))
		path := filepath.Join(t.TempDir(), "changed.tar.gz")
		storagecheck.OK(t, os.WriteFile(path, out.Bytes(), 0600))
		return path
	}
	t.Run("flipped byte", func(t *testing.T) {
		path := rewrite(t, false, func(_ *tar.Writer, hdr *tar.Header, body []byte) []byte {
			if hdr.Name == "runs/r1.jsonl" {
				body[0] ^= 1
			}
			return body
		})
		if _, err := CheckBackup(path); !errors.Is(err, ErrBackupDamaged) {
			t.Fatalf("tampered member: %v", err)
		}
	})
	t.Run("inserted member", func(t *testing.T) {
		path := rewrite(t, false, func(tw *tar.Writer, hdr *tar.Header, body []byte) []byte {
			if hdr.Name == "runs/r1.jsonl" {
				extra(t, tw)
			}
			return body
		})
		if _, err := CheckBackup(path); !errors.Is(err, ErrBackupDamaged) {
			t.Fatalf("inserted member: %v", err)
		}
	})
	t.Run("trailing member", func(t *testing.T) {
		path := rewrite(t, true, func(_ *tar.Writer, _ *tar.Header, body []byte) []byte { return body })
		if _, err := CheckBackup(path); !errors.Is(err, ErrBackupDamaged) {
			t.Fatalf("trailing member: %v", err)
		}
	})
}
