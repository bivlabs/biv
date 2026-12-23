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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/authflow"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/server/rpc"
	"github.com/bivlabs/biv/core/internal/skills"
	"github.com/bivlabs/biv/core/internal/storagemigrate"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

func activateProfile(t *testing.T, dir string) string {
	t.Helper()
	_, err := callStorage(t, dir, "migrate", "--backup-dir", filepath.Join(t.TempDir(), "backup"))
	storageOK(t, err)
	path, err := activeStatePath(dir)
	storageOK(t, err)
	if path == "" {
		t.Fatal("migration did not activate SQL")
	}
	return path
}

func TestStorageFreshSQLAndTwoRestarts(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	storageOK(t, os.Chmod(dir, 0700))
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var keyDigest [32]byte
	func() {
		release, err := server.LockInstance(dir)
		storageOK(t, err)
		defer func() { storageOK(t, release()) }()
		path, err := resolveRuntimeStorage(ctx, dir)
		storageOK(t, err)
		raw, err := os.ReadFile(filepath.Join(dir, access.ProfileFile))
		storageOK(t, err)
		keyDigest = sha256.Sum256(raw)
		s, err := openRuntimeState(ctx, dir, path, backends(nil))
		storageOK(t, err)
		defer func() { storageOK(t, s.close()) }()
		if s.engine == nil || s.db == nil || s.extensions == nil {
			t.Fatal("new profile did not select SQL stores")
		}
		e, err := core.New(ctx, core.Config{Directory: dir, Credentials: s.auth, State: s.engine})
		storageOK(t, err)
		defer func() { storageOK(t, e.Close()) }()
		_, err = e.Memory.Apply(ctx, memory.Change{Key: memory.Key{Scope: "user", ID: "live"}, RequestID: "live", Content: "written by engine"}, memory.Origin{Kind: "operator"})
		storageOK(t, err)
		doc := modelroster.Empty()
		doc.Providers["openai"] = []string{"live"}
		_, err = e.Roster.Put(ctx, doc)
		storageOK(t, err)
		_, err = e.Roster.SetDefault(ctx, &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "live"})
		storageOK(t, err)
		_, err = e.Roster.SetSlots(ctx, []modelroster.Slot{{Name: "live", Primary: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "live"}, SwitchAt: 10}})
		storageOK(t, err)
		storageOK(t, e.Quota.Record(quota.Status{Provider: "openai", Auth: "oauth", BindingID: "live", ObservedAt: time.Now().UTC(), Source: "response", Windows: []quota.Window{{Name: "short", UsedPercent: 10}}}))
		_, err = e.Drafts.Put(ctx, drafts.Change{Key: drafts.Key{Workspace: dir}, RequestID: "live", Text: "live"})
		storageOK(t, err)
		_, err = e.Skills.DecideFolderSkills(ctx, dir, skills.FolderAllowed)
		storageOK(t, err)
		_, err = s.route.Enable(ctx, "/usr/bin/false", true)
		storageOK(t, err)
		_, err = s.auth.Change(ctx, access.ChangeInput{RequestID: "live", Operation: access.Delete, Provider: provider.OpenAI, Mode: provider.APIKey})
		storageOK(t, err)
		login, err := s.logins.Start(ctx, "screen", authflow.StartRequest{RequestID: "live", Provider: provider.OpenAI})
		storageOK(t, err)
		if !login.State.Terminal() {
			_, err = s.logins.Cancel(ctx, login.LoginID)
			storageOK(t, err)
		}
	}()
	_, err := callStorage(t, dir, "verify")
	storageOK(t, err)
	for range 2 {
		func() {
			release, err := server.LockInstance(dir)
			storageOK(t, err)
			defer func() { storageOK(t, release()) }()
			path, err := resolveRuntimeStorage(ctx, dir)
			storageOK(t, err)
			s, err := openRuntimeState(ctx, dir, path, backends(nil))
			storageOK(t, err)
			defer func() { storageOK(t, s.close()) }()
			e, err := core.New(ctx, core.Config{Directory: dir, State: s.engine})
			storageOK(t, err)
			defer func() { storageOK(t, e.Close()) }()
			entry, err := e.Memory.Get(memory.Key{Scope: "user", ID: "live"})
			storageOK(t, err)
			if entry.Content != "written by engine" {
				t.Fatal(entry)
			}
		}()
	}
	raw, err := os.ReadFile(filepath.Join(dir, access.ProfileFile))
	storageOK(t, err)
	if sha256.Sum256(raw) != keyDigest {
		t.Fatal("auth metadata or restart rewrote signing envelope")
	}
	r, err := storagemigrate.Plan(dir)
	storageOK(t, err)
	for _, src := range r.Sources {
		if src.Missing != (src.Name != "access") {
			t.Fatal("unexpected legacy source", src.Name)
		}
	}
}

func TestStorageSingleLegacySourceRefusesBeforeReadiness(t *testing.T) {
	ServeEnvKeep(t)
	t.Setenv("TMPDIR", "/tmp")
	source := serveProfile(t)
	report, err := storagemigrate.Plan(source)
	storageOK(t, err)
	for _, src := range report.Sources {
		t.Run(src.Name, func(t *testing.T) {
			dir := t.TempDir()
			storageOK(t, os.Chmod(dir, 0700))
			for _, file := range src.Files {
				b, err := os.ReadFile(filepath.Join(source, file.Path))
				storageOK(t, err)
				dst := filepath.Join(dir, file.Path)
				storageOK(t, os.MkdirAll(filepath.Dir(dst), 0700))
				storageOK(t, os.WriteFile(dst, b, 0600))
			}
			var out bytes.Buffer
			err := Run(t.Context(), []string{"--data-dir", dir, "serve"}, Streams{Out: &out, Err: io.Discard})
			if err == nil || !strings.Contains(err.Error(), "biv-core storage migrate --dry-run") || !strings.Contains(err.Error(), "biv-core storage migrate --backup-dir <dir>") || out.Len() != 0 {
				t.Fatalf("serve: %v; readiness %q", err, &out)
			}
			for _, path := range []string{server.Socket(dir), rpc.Socket(dir), filepath.Join(dir, "storage-format")} {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatal(path, err)
				}
			}
		})
	}
}

func TestStorageRefusal(t *testing.T) {
	ServeEnvKeep(t)
	t.Setenv("TMPDIR", "/tmp")
	for _, name := range []string{"invalid-json", "format", "missing-generation", "missing-database", "truncated", "damaged", "new-version", "unknown-set", "lost-pointer", "missing-key"} {
		t.Run(name, func(t *testing.T) {
			dir := serveProfile(t)
			storageOK(t, control.Initialize(filepath.Join(dir, "control")))
			path := activateProfile(t, dir)
			pointer := filepath.Join(dir, "storage-format")
			want := ""
			switch name {
			case "invalid-json":
				storageOK(t, os.WriteFile(pointer, []byte("{"), 0600))
				want = "storage-format"
			case "format":
				storageOK(t, os.WriteFile(pointer, []byte(`{"format":2}`), 0600))
				want = "unsupported storage format 2"
			case "missing-generation":
				storageOK(t, os.Rename(filepath.Dir(path), filepath.Join(dir, "removed")))
				want = filepath.Base(filepath.Dir(path))
			case "missing-database":
				storageOK(t, os.Remove(path))
				want = "state.sqlite"
			case "truncated", "damaged":
				n := 0
				if name == "damaged" {
					n = 4096
				}
				storageOK(t, os.WriteFile(path, bytes.Repeat([]byte("x"), n), 0600))
				want = "state.sqlite"
			case "new-version", "unknown-set":
				db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
				storageOK(t, err)
				stmt := "INSERT INTO schema_migrations_memory VALUES(99, x'00', '')"
				want = "newer schema"
				if name == "unknown-set" {
					stmt, want = "CREATE TABLE schema_migrations_future(version INTEGER)", "unknown migration set"
				}
				storageOK(t, db.Write(t.Context(), func(tx *sql.Tx) error { _, err := tx.Exec(stmt); return err }))
				storageOK(t, db.Close())
			case "lost-pointer":
				storageOK(t, os.Remove(pointer))
				want = "storage-format missing"
			case "missing-key":
				storageOK(t, os.Remove(filepath.Join(dir, "auth-control", "auth-state.json")))
				want = "authentication"
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			var out bytes.Buffer
			err := Run(ctx, []string{"--data-dir", dir, "serve"}, Streams{Out: &out, Err: io.Discard})
			if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "biv-core storage status") || out.Len() != 0 {
				t.Fatalf("serve: %v; readiness: %q", err, &out)
			}
			for _, path := range []string{server.Socket(dir), rpc.Socket(dir)} {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("socket not released", path, err)
				}
			}
			if name == "new-version" || name == "unknown-set" {
				db, err := sqlite.OpenCheckpointed(t.Context(), path)
				storageOK(t, err)
				defer func() { storageOK(t, db.Close()) }()
				var entries int
				storageOK(t, db.Read(t.Context(), func(tx *sql.Tx) error {
					return tx.QueryRow(`SELECT count(*) FROM authflow_event WHERE state='interrupted'`).Scan(&entries)
				}))
				if entries != 0 {
					t.Fatal("login recovery wrote into an unsupported generation")
				}
			}
		})
	}
}

func TestStorageStageOnly(t *testing.T) {
	dir := t.TempDir()
	stage := filepath.Join(dir, "storage", ".stage-"+storagemigrate.NewGeneration())
	storageOK(t, os.MkdirAll(stage, 0700))
	path, err := activeStatePath(dir)
	storageOK(t, err)
	if path != "" {
		t.Fatal("unpublished stage selected")
	}
	layout, err := storageLayout(dir, "")
	storageOK(t, err)
	if len(layout.Stages) != 1 {
		t.Fatal("stage not reported", layout)
	}
}

func TestStorageOfflineSettings(t *testing.T) {
	dir := serveProfile(t)
	activateProfile(t, dir)
	before := inventoryFiles(t, dir)
	for _, args := range [][]string{{"models", "slots", "set"}, {"models", "roster", "add", "openai", "offline"}, {"models", "default", "clear"}, {"skills", "folders", "allow", dir}, {"skills", "packs", "add", dir}} {
		err := Run(t.Context(), append([]string{"--data-dir", dir}, args...), Streams{In: strings.NewReader(`{"slots":[]}`), Out: io.Discard, Err: io.Discard})
		if err == nil {
			t.Fatal(args, err)
		}
	}
	after := inventoryFiles(t, dir)
	for p, f := range before {
		if f.Mode.IsRegular() && after[p] != f {
			t.Fatal("offline command modified", p)
		}
	}
}

func TestStorageAbsentSourcesStayAbsent(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	dir := serveProfile(t)
	for _, p := range []string{"models-roster", "models-roster.initialized", "claude-code/biv-core-route.json", "auth-logins/logins.json"} {
		storageOK(t, os.RemoveAll(filepath.Join(dir, p)))
	}
	path := activateProfile(t, dir)
	for _, p := range []string{"models-roster.initialized", "skills-catalog/state.json", "quota/state.json", "memory.jsonl", "claude-code/biv-core-route.json", "auth-logins/logins.json", "drafts/7eec9a00e87c0ab16b441b0a555544575ffb93f377f8a044bcddb1c4a7c60cac.json"} {
		storageOK(t, os.WriteFile(filepath.Join(dir, p), []byte("not JSON"), 0600))
	}
	s, err := openRuntimeState(t.Context(), dir, path, backends(nil))
	storageOK(t, err)
	defer func() { storageOK(t, s.close()) }()
	e, err := core.New(t.Context(), core.Config{Directory: dir, State: s.engine})
	storageOK(t, err)
	defer func() { storageOK(t, e.Close()) }()
	models, err := e.Roster.Get()
	storageOK(t, err)
	activeGolden(t, "modelroster", "fresh", models)
	slots, err := e.Roster.Slots()
	storageOK(t, err)
	activeGolden(t, "modelroster", "missing_slots", slots)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	status := s.route.Status(t.Context())
	activeGolden(t, "provider/claudecode", "missing", struct {
		Enabled    bool   `json:"enabled"`
		Executable string `json:"executable,omitempty"`
	}{status.Enabled, status.Executable})
}

func TestStorageActiveWrites(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	dir := serveProfile(t)
	storageOK(t, os.Mkdir(filepath.Join(dir, "credentials"), 0700))
	storageOK(t, os.WriteFile(filepath.Join(dir, "credentials", "openai-oauth.credential"), []byte("fixture"), 0600))
	path := activateProfile(t, dir)
	before := inventoryFiles(t, dir)
	folder := t.TempDir()
	for boot := range 3 {
		if !t.Run([]string{"write", "restart-one", "restart-two"}[boot], func(t *testing.T) {
			s, err := openRuntimeState(t.Context(), dir, path, backends(nil))
			storageOK(t, err)
			defer func() { storageOK(t, s.close()) }()
			e, err := core.New(t.Context(), core.Config{Directory: dir, State: s.engine, Credentials: s.auth})
			storageOK(t, err)
			defer func() { storageOK(t, e.Close()) }()
			if boot == 0 {
				checkActiveObservations(t, s, e)
				_, err := e.Memory.Apply(t.Context(), memory.Change{Key: memory.Key{Scope: "user", ID: "fresh"}, RequestID: "fresh", Content: "SQL only"}, memory.Origin{Kind: "operator"})
				storageOK(t, err)
				slots, err := e.Roster.Slots()
				storageOK(t, err)
				slot := slots[0]
				slot.Name = "active"
				_, err = e.Roster.SetSlots(t.Context(), []modelroster.Slot{slot})
				storageOK(t, err)
				_, err = e.Drafts.Put(t.Context(), drafts.Change{Key: drafts.Key{Workspace: "/work", SessionID: "new"}, RequestID: "new", Text: "SQL only"})
				storageOK(t, err)
				_, err = e.Skills.DecideFolderSkills(t.Context(), folder, skills.FolderDeclined)
				storageOK(t, err)
				_, err = s.route.Disable(t.Context())
				storageOK(t, err)
				login, err := s.logins.Start(t.Context(), "screen", authflow.StartRequest{RequestID: "active-login", Provider: provider.OpenAI, ExpectedAuthRevision: 1})
				storageOK(t, err)
				if !login.State.Terminal() {
					_, err = s.logins.Cancel(t.Context(), login.LoginID)
					storageOK(t, err)
				}
			}
			for _, query := range []string{
				`SELECT count(*) FROM memory_event WHERE request_id='fresh'`,
				`SELECT count(*) FROM roster_slot WHERE name='active'`,
				`SELECT count(*) FROM drafts_current WHERE text='SQL only'`,
				`SELECT count(*) FROM skills_catalog WHERE name='folders' AND instr(body,?)>0`,
				`SELECT count(*) FROM claudecode_setting WHERE enabled=0`,
				`SELECT count(*) FROM authflow_event WHERE state='interrupted'`,
				`SELECT count(*) FROM authflow_login WHERE request_id='active-login'`,
				`SELECT count(*) FROM access_route WHERE auth_state='recovery_required'`,
			} {
				var args []any
				if strings.Contains(query, "?") {
					resolved, err := filepath.EvalSymlinks(folder)
					storageOK(t, err)
					args = append(args, resolved)
				}
				var n int
				storageOK(t, s.db.Read(t.Context(), func(tx *sql.Tx) error { return tx.QueryRow(query, args...).Scan(&n) }))
				if n != 1 {
					t.Fatalf("boot %d: %s returned %d", boot, query, n)
				}
			}
		}) {
			break
		}
	}
	after := inventoryFiles(t, dir)
	for p, f := range before {
		if (strings.HasSuffix(p, ".json") || strings.HasSuffix(p, ".jsonl") || strings.HasSuffix(p, ".initialized")) && after[p] != f {
			t.Errorf("legacy file changed: %s", p)
		}
	}
}

func activeGolden(t *testing.T, owner, field string, v any) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", owner, "testdata", "storage.golden.json"))
	storageOK(t, err)
	var m map[string]json.RawMessage
	storageOK(t, json.Unmarshal(b, &m))
	var want bytes.Buffer
	storageOK(t, json.Compact(&want, m[field]))
	got, err := json.Marshal(v)
	storageOK(t, err)
	if !bytes.Equal(got, want.Bytes()) {
		t.Fatalf("%s.%s: got %s, want %s", owner, field, got, &want)
	}
}

func checkActiveObservations(t *testing.T, s *runtimeState, e *core.Engine) {
	t.Helper()
	ctx := t.Context()
	mem, err := e.Memory.ApplicabilitySnapshot()
	storageOK(t, err)
	activeGolden(t, "memory", "latest", mem)
	hist, err := e.Memory.History(memory.Key{Scope: "user", ID: "old"})
	storageOK(t, err)
	activeGolden(t, "memory", "erased_history", hist)
	ctrl, err := e.Memory.Control(memory.ControlKey{Workspace: "/work", SessionID: "session"})
	storageOK(t, err)
	activeGolden(t, "memory", "control", ctrl)
	proj, err := e.Memory.ProjectFor("/work")
	storageOK(t, err)
	activeGolden(t, "memory", "project", proj)
	old, found, err := e.Memory.Receipt(ctx, memory.Change{Key: memory.Key{Scope: "user", ID: "old"}, RequestID: "first", Content: "***"}, memory.Origin{Kind: "operator"})
	storageOK(t, err)
	if !found {
		t.Fatal("missing historical memory receipt")
	}
	activeGolden(t, "memory", "historical_receipt", old)
	models, err := e.Roster.Get()
	storageOK(t, err)
	activeGolden(t, "modelroster", "models", models)
	slots, err := e.Roster.Slots()
	storageOK(t, err)
	activeGolden(t, "modelroster", "slots", slots)
	pin, err := e.Roster.Default()
	storageOK(t, err)
	activeGolden(t, "modelroster", "cleared_default", pin)
	q, err := e.Quota.List()
	storageOK(t, err)
	activeGolden(t, "quota", "list", q)
	routing, err := e.Quota.Routing()
	storageOK(t, err)
	activeGolden(t, "quota", "routing", routing)
	storageOK(t, e.Quota.Record(quota.Status{Provider: "openai", Auth: "oauth", BindingID: "one", Source: "response", ObservedAt: time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC), Windows: []quota.Window{{Name: "short", UsedPercent: 11}}}))
	routing, err = e.Quota.Routing()
	storageOK(t, err)
	activeGolden(t, "quota", "routing_at_reset_observation", routing)
	d, err := e.Drafts.Get(ctx, drafts.Key{Workspace: "/work", SessionID: "chat"})
	storageOK(t, err)
	activeGolden(t, "drafts", "current", d)
	key := drafts.Key{Workspace: "/work", SessionID: "chat"}
	for rev := uint64(2); rev < 32; rev++ {
		_, err := e.Drafts.Put(ctx, drafts.Change{Key: key, RequestID: fmt.Sprintf("edit-%d", rev), ExpectedRevision: rev, Text: "later"})
		storageOK(t, err)
	}
	oldDraft, err := e.Drafts.Put(ctx, drafts.Change{Key: key, RequestID: "first", Text: "first"})
	storageOK(t, err)
	activeGolden(t, "drafts", "oldest_at_capacity", oldDraft)
	_, err = e.Drafts.Put(ctx, drafts.Change{Key: key, RequestID: "last", ExpectedRevision: 32, Text: "last"})
	storageOK(t, err)
	nextDraft, err := e.Drafts.Put(ctx, drafts.Change{Key: key, RequestID: "attach", ExpectedRevision: 1, Text: "current", Images: &d.Images})
	storageOK(t, err)
	activeGolden(t, "drafts", "oldest_after_eviction", nextDraft)
	packs, err := e.Skills.PackRoots()
	storageOK(t, err)
	activeGolden(t, "skills", "packs", packs)
	receipt, err := e.Skills.Reload(ctx, skills.ReloadRequest{Workspace: "/work", RequestID: "clear", ApprovedRoots: []skills.Root{}})
	storageOK(t, err)
	activeGolden(t, "skills", "historical_receipt", receipt)
	catalog, err := e.Skills.Check(ctx, "/work", "workspace", nil)
	storageOK(t, err)
	var roots []skills.Root
	for _, r := range catalog.Roots {
		if !r.Default {
			roots = append(roots, r.Root)
		}
	}
	activeGolden(t, "skills", "roots", roots)
	activeGolden(t, "skills", "revision", catalog.Revision)
	var folders struct{ Folders map[string]string }
	var body string
	storageOK(t, s.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT body FROM skills_catalog WHERE name='folders'`).Scan(&body)
	}))
	storageOK(t, json.Unmarshal([]byte(body), &folders))
	if _, found := folders.Folders["/missing"]; found {
		t.Fatal("unexpected folder decision")
	}
	folders.Folders["/missing"] = skills.FolderUndecided
	activeGolden(t, "skills", "folder_decisions", folders.Folders)
	status := s.route.Status(ctx)
	activeGolden(t, "provider/claudecode", "configured", struct {
		Enabled    bool   `json:"enabled"`
		Executable string `json:"executable"`
	}{status.Enabled, status.Executable})
	a, err := s.auth.Status(ctx, provider.OpenAI, provider.OAuth)
	storageOK(t, err)
	activeGolden(t, "access", "status", a)
	inspect, err := s.auth.Inspect(ctx, provider.OpenAI, provider.OAuth)
	storageOK(t, err)
	activeGolden(t, "access", "inspect", inspect)
	pending, err := s.auth.Status(ctx, provider.Anthropic, provider.OAuth)
	storageOK(t, err)
	activeGolden(t, "access", "pending_status", pending)
	signed, found, err := s.auth.LookupChange(ctx, "signed")
	storageOK(t, err)
	if !found {
		t.Fatal("missing access receipt")
	}
	activeGolden(t, "access", "receipt", signed)
	retry, err := s.auth.Change(ctx, access.ChangeInput{RequestID: "signed", Operation: access.Set, Provider: provider.OpenAI, Mode: provider.OAuth,
		Credential: provider.Credential{Mode: provider.OAuth, AccessToken: "fixture-access-only", RefreshToken: "fixture-refresh-only"}})
	storageOK(t, err)
	activeGolden(t, "access", "retry", retry)
	lease, release, err := s.auth.Acquire(ctx, provider.OpenAI, provider.OAuth, a.BindingID)
	storageOK(t, err)
	release()
	activeGolden(t, "access", "lease", lease)
	present, err := s.auth.Configured(provider.OpenAI, provider.OAuth)
	storageOK(t, err)
	activeGolden(t, "access", "present", present)
	activeGolden(t, "access", "availability", s.auth.Availability(provider.OpenAI, provider.OAuth))
	checkAccessRows(t, s.db)
	id := strings.Repeat("1", 64)
	info, events, _, err := s.logins.Events(ctx, id, 0)
	storageOK(t, err)
	activeGolden(t, "authflow", "cursor_info", info)
	activeGolden(t, "authflow", "events", events)
	view, err := s.logins.Info(ctx, id)
	storageOK(t, err)
	activeGolden(t, "authflow", "info", view)
	login, err := s.logins.Start(ctx, "screen", authflow.StartRequest{RequestID: "start", Provider: provider.OpenAI})
	storageOK(t, err)
	activeGolden(t, "authflow", "retry", login)
}

func checkAccessRows(t *testing.T, db *sqlite.DB) {
	t.Helper()
	type bits struct{ Pending, Managed bool }
	type fingerprint struct{ Fingerprint string }
	routes := make(map[string]bits)
	requests := make(map[string]fingerprint)
	storageOK(t, db.Read(t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT route,pending,managed FROM access_route`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			var v bits
			if err := rows.Scan(&k, &v.Pending, &v.Managed); err != nil {
				return err
			}
			routes[k] = v
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(`SELECT request_id,fingerprint FROM access_request`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			var v fingerprint
			if err := rows.Scan(&k, &v.Fingerprint); err != nil {
				return err
			}
			requests[k] = v
		}
		return rows.Err()
	}))
	activeGolden(t, "access", "route_bits", routes)
	activeGolden(t, "access", "fingerprints", requests)
}
