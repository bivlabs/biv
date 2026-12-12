package cli_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/credentials"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/reminders"
	"github.com/bivlabs/biv/core/internal/removal"
	"github.com/bivlabs/biv/core/internal/store/reservations"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

const (
	v1RecordsStores       = "../testdata/v1records/stores"
	v1RecordsStoresGolden = "../testdata/v1records/stores.golden.json"
	v1RecordsVault        = "../testdata/v1records/vault"
	v1RecordsVaultPath    = "/private/tmp/biv-v1records-vault/credentials"
	v1RecordsWorkspace    = "/private/tmp/biv-v1records/work"
)

type v1RecordsStoresState struct {
	Reservations []reservations.Record `json:"reservations"`
	Removals     []removal.Record      `json:"removals"`
	Marks        []removal.Mark        `json:"marks"`
	Reminders    []reminders.Entry     `json:"reminders"`
	Operator     control.Descriptor    `json:"operator"`
	Clients      map[string]string     `json:"clients"`
	Browser      browser.Config        `json:"browser"`
	Readiness    any                   `json:"browser_readiness"`
	ProfileKept  bool                  `json:"browser_profile_rewritten_same"`
	Vault        v1RecordsCredential   `json:"vault"`
}

type v1RecordsCredential struct {
	Mode        provider.AuthMode `json:"mode"`
	TokenSHA256 string            `json:"token_sha256"`
}

func TestV1RecordsStoresReread(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if os.Getenv("BIV_V1_RECORDS_UPDATE") == "records" {
		v1RecordsWriteStores(t)
	}
	vault, release := v1RecordsVaultAt(t, v1RecordsVault)
	defer release()
	first := v1RecordsReadStores(t, v1RecordsInstall(t, v1RecordsStores), vault)
	got, err := json.MarshalIndent(first, "", "  ")
	storagecheck.OK(t, err)
	got = append(got, '\n')
	if os.Getenv("BIV_V1_RECORDS_UPDATE") != "" {
		storagecheck.OK(t, os.WriteFile(v1RecordsStoresGolden, got, 0644))
	}
	want, err := os.ReadFile(v1RecordsStoresGolden)
	storagecheck.OK(t, err)
	if !bytes.Equal(got, want) {
		i := 0
		for i < min(len(got), len(want)) && got[i] == want[i] {
			i++
		}
		t.Fatalf("the version-1 store records read differently from %s at byte %d", v1RecordsStoresGolden, i)
	}
	dir, vault := v1RecordsRecode(t, first)
	if second := v1RecordsReadStores(t, dir, vault); !reflect.DeepEqual(first, second) {
		t.Fatalf("the re-encoded records read differently:\n%+v\n%+v", first, second)
	}
}

func v1RecordsInstall(t *testing.T, from string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), filepath.Base(from))
	storagecheck.OK(t, filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dir, rel), 0700)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, rel), data, 0600)
	}))
	storagecheck.OK(t, os.Chmod(dir, 0700))
	return dir
}

func v1RecordsReadStores(t *testing.T, dir, vaultDir string) v1RecordsStoresState {
	t.Helper()
	var st v1RecordsStoresState
	res, records, err := reservations.Open(dir)
	storagecheck.OK(t, err)
	st.Reservations = records
	storagecheck.OK(t, res.Close())
	reg, err := removal.Open(dir)
	storagecheck.OK(t, err)
	st.Removals = reg.Records()
	storagecheck.OK(t, reg.Close())
	marks, err := removal.OpenMarks(dir, func(err error) { t.Errorf("a leave mark was skipped: %v", err) })
	storagecheck.OK(t, err)
	st.Marks = marks.Holding()
	if kept, ok := marks.Marked("v1-other"); ok {
		st.Marks = append(st.Marks, kept)
	}
	storagecheck.OK(t, marks.Close())
	rem, err := reminders.Open(dir)
	storagecheck.OK(t, err)
	st.Reminders, err = rem.List(v1RecordsWorkspace)
	storagecheck.OK(t, err)
	storagecheck.OK(t, rem.Close())
	st.Operator, st.Clients = v1RecordsReadClients(t, filepath.Join(dir, "control"))
	b := browser.New(filepath.Join(dir, "browser"))
	st.Browser, err = b.Configuration()
	storagecheck.OK(t, err)
	st.Readiness, err = b.Inspect()
	storagecheck.OK(t, err)
	profile := filepath.Join(dir, "browser", "profiles", "records", "profile.json")
	before, err := os.ReadFile(profile)
	storagecheck.OK(t, err)
	storagecheck.OK(t, b.MarkReady("records"))
	after, err := os.ReadFile(profile)
	storagecheck.OK(t, err)
	st.ProfileKept = bytes.Equal(before, after)
	storagecheck.OK(t, b.Close())
	c, err := credentials.New(vaultDir).Load(t.Context(), provider.Anthropic, provider.APIKey)
	storagecheck.OK(t, err)
	st.Vault = v1RecordsCredential{Mode: c.Mode, TokenSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(c.AccessToken)))}
	return st
}

func v1RecordsRecode(t *testing.T, st v1RecordsStoresState) (string, string) {
	t.Helper()
	dir := v1RecordsInstall(t, v1RecordsStores)
	for _, name := range []string{"threads", "removed"} {
		storagecheck.OK(t, os.RemoveAll(filepath.Join(dir, name)))
	}
	res, _, err := reservations.Open(dir)
	storagecheck.OK(t, err)
	for _, r := range st.Reservations {
		storagecheck.OK(t, res.Append(r))
	}
	storagecheck.OK(t, res.Close())
	reg, err := removal.Open(dir)
	storagecheck.OK(t, err)
	for _, r := range st.Removals {
		storagecheck.OK(t, reg.Append(r))
	}
	storagecheck.OK(t, reg.Close())
	marks, err := removal.OpenMarks(dir, func(err error) { t.Error(err) })
	storagecheck.OK(t, err)
	for _, m := range st.Marks {
		storagecheck.OK(t, marks.Append(m))
	}
	storagecheck.OK(t, marks.Close())
	b := browser.New(filepath.Join(dir, "browser"))
	storagecheck.OK(t, b.Configure(st.Browser))
	storagecheck.OK(t, b.Close())
	vault := v1RecordsVaultPath
	c, err := credentials.New(vault).Load(t.Context(), provider.Anthropic, provider.APIKey)
	storagecheck.OK(t, err)
	records, err := filepath.Glob(filepath.Join(vault, "*.credential"))
	storagecheck.OK(t, err)
	for _, r := range records {
		storagecheck.OK(t, os.Remove(r))
	}
	storagecheck.OK(t, credentials.New(vault).Save(t.Context(), provider.Anthropic, c))
	return dir, vault
}

func v1RecordsWriteStores(t *testing.T) {
	t.Helper()
	ws := v1RecordsWorkspace
	storagecheck.OK(t, os.MkdirAll(ws, 0700))
	t.Cleanup(func() { storagecheck.OK(t, os.RemoveAll(filepath.Dir(ws))) })
	dir := filepath.Join(t.TempDir(), "stores")
	storagecheck.OK(t, os.Mkdir(dir, 0700))
	at := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	res, _, err := reservations.Open(dir)
	storagecheck.OK(t, err)
	storagecheck.OK(t, res.Append(reservations.Record{Thread: "v1-thread", Workspace: ws, CreatedAt: at, Key: strings.Repeat("1", 64), Digest: strings.Repeat("a", 64)}))
	storagecheck.OK(t, res.Append(reservations.Record{Thread: "v1-fork", Workspace: ws, CreatedAt: at, Key: strings.Repeat("2", 64), Digest: strings.Repeat("b", 64),
		Parent: "v1-thread", ForkRun: "v1-run", ForkSeq: 7, ForkFrom: ws}))
	storagecheck.OK(t, res.Close())
	reg, err := removal.Open(dir)
	storagecheck.OK(t, err)
	gone := removal.Record{Version: 1, ID: "v1-removal", State: removal.Removed, Thread: "v1-thread", Workspace: ws, Title: "a removed conversation",
		Created: at, Turns: 2, Runs: []removal.RunFile{{ID: "v1-run", RequestID: "v1-request", SHA256: strings.Repeat("c", 64), Bytes: 120}},
		Reads: []string{"v1-read"}, Reminders: []string{"v1-reminder"}, Until: at.AddDate(0, 0, 30)}
	storagecheck.OK(t, reg.Append(gone))
	gone.State = removal.Restored
	storagecheck.OK(t, reg.Append(gone))
	storagecheck.OK(t, reg.Close())
	marks, err := removal.OpenMarks(dir, func(err error) { t.Error(err) })
	storagecheck.OK(t, err)
	storagecheck.OK(t, marks.Append(removal.Mark{Version: 1, Thread: "v1-thread", Workspace: ws, State: removal.LeaveMarked, PriorMode: "on", Revision: 4, At: at}))
	storagecheck.OK(t, marks.Append(removal.Mark{Version: 1, Thread: "v1-other", Workspace: ws, State: removal.LeaveKept, At: at}))
	storagecheck.OK(t, marks.Close())
	v1RecordsWriteReminders(t, dir, at)
	v1RecordsWriteClient(t, filepath.Join(dir, "control"), ws)
	b := browser.New(filepath.Join(dir, "browser"))
	storagecheck.OK(t, b.Configure(browser.Config{Executable: "/usr/bin/true"}))
	storagecheck.OK(t, b.CreateProfile(browser.Profile{Name: "records", Origins: []string{"https://records.example"}}))
	storagecheck.OK(t, b.MarkReady("records"))
	storagecheck.OK(t, b.Close())
	v1RecordsWriteVault(t)
	storagecheck.OK(t, os.RemoveAll(v1RecordsStores))
	storagecheck.OK(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(d.Name(), "lock") || d.Name() == "lease" {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		storagecheck.OK(t, os.MkdirAll(filepath.Dir(filepath.Join(v1RecordsStores, rel)), 0755))
		return os.WriteFile(filepath.Join(v1RecordsStores, rel), data, 0644)
	}))
}

func v1RecordsWriteReminders(t *testing.T, dir string, at time.Time) {
	t.Helper()
	s, err := reminders.Open(dir)
	storagecheck.OK(t, err)
	daily, err := s.Add(reminders.Draft{Workspace: v1RecordsWorkspace, Conversation: "v1-thread", Words: "check the totals",
		First: at, Zone: "UTC", Recurrence: reminders.Recurrence{Repeat: reminders.Daily}}, at.Add(-time.Hour))
	storagecheck.OK(t, err)
	for day := range 2 {
		_, err := s.Fired(v1RecordsWorkspace, daily.ID, at.AddDate(0, 0, day), "", "sign_in_required")
		storagecheck.OK(t, err)
	}
	_, err = s.Fired(v1RecordsWorkspace, daily.ID, at.AddDate(0, 0, 2), "v1-run", "")
	storagecheck.OK(t, err)
	_, err = s.Settled(v1RecordsWorkspace, daily.ID, "v1-run", reminders.RunFailed, "model_failed", at.AddDate(0, 0, 2).Add(time.Minute))
	storagecheck.OK(t, err)
	once, err := s.Add(reminders.Draft{Workspace: v1RecordsWorkspace, Conversation: "v1-thread", Words: "send the note",
		First: at.Add(time.Hour), Zone: "UTC", Recurrence: reminders.Recurrence{Repeat: reminders.Once}}, at)
	storagecheck.OK(t, err)
	_, err = s.Pause(v1RecordsWorkspace, once.ID, at.Add(time.Minute))
	storagecheck.OK(t, err)
	storagecheck.OK(t, s.Close())
}

func v1RecordsWriteClient(t *testing.T, dir, ws string) {
	t.Helper()
	storagecheck.OK(t, control.Initialize(dir))
	s, err := control.Open(dir)
	storagecheck.OK(t, err)
	token, err := control.ReadOperatorToken(dir)
	storagecheck.OK(t, err)
	operator, err := s.Authenticate(token)
	storagecheck.OK(t, err)
	issued, err := s.Register(operator, control.Registration{RequestID: "v1-client", ClientName: "records", Workspaces: []string{ws},
		Grants: []string{"read", "submit"}, ExpiresAt: time.Now().Add(time.Hour).UTC(), Limits: control.Limits{MaxActiveRuns: 2}})
	storagecheck.OK(t, err)
	storagecheck.OK(t, s.Revoke(operator, issued.Client.ID))
	storagecheck.OK(t, s.Close())
}

func v1RecordsReadClients(t *testing.T, dir string) (control.Descriptor, map[string]string) {
	t.Helper()
	s, err := control.Open(dir)
	storagecheck.OK(t, err)
	defer func() { storagecheck.OK(t, s.Close()) }()
	token, err := control.ReadOperatorToken(dir)
	storagecheck.OK(t, err)
	operator, err := s.Authenticate(token)
	storagecheck.OK(t, err)
	data, err := os.ReadFile(filepath.Join(dir, "clients.jsonl"))
	storagecheck.OK(t, err)
	clients := map[string]string{}
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var named struct {
			ID string `json:"client_id"`
		}
		storagecheck.OK(t, json.Unmarshal(line, &named))
		if id := named.ID; id != "" && id != operator.Descriptor().ID {
			_, err := s.Client(id)
			switch {
			case err == nil:
				clients[id] = "live"
			case errors.Is(err, control.ErrRevoked):
				clients[id] = "revoked"
			default:
				clients[id] = err.Error()
			}
		}
	}
	return operator.Descriptor(), clients
}

func v1RecordsVaultAt(t *testing.T, from string) (string, func()) {
	t.Helper()
	lock, err := os.OpenFile(filepath.Dir(v1RecordsVaultPath)+".lock", os.O_CREATE|os.O_RDWR, 0600)
	storagecheck.OK(t, err)
	storagecheck.OK(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX))
	release := func() {
		storagecheck.OK(t, os.RemoveAll(filepath.Dir(v1RecordsVaultPath)))
		storagecheck.OK(t, lock.Close())
	}
	storagecheck.OK(t, os.RemoveAll(filepath.Dir(v1RecordsVaultPath)))
	storagecheck.OK(t, os.MkdirAll(v1RecordsVaultPath, 0700))
	storagecheck.OK(t, os.Chmod(filepath.Dir(v1RecordsVaultPath), 0700))
	if from != "" {
		files, err := os.ReadDir(from)
		storagecheck.OK(t, err)
		for _, f := range files {
			data, err := os.ReadFile(filepath.Join(from, f.Name()))
			storagecheck.OK(t, err)
			storagecheck.OK(t, os.WriteFile(filepath.Join(v1RecordsVaultPath, f.Name()), data, 0600))
		}
	}
	return v1RecordsVaultPath, release
}

func v1RecordsWriteVault(t *testing.T) {
	t.Helper()
	vault, release := v1RecordsVaultAt(t, "")
	defer release()
	key := "fixture" + "-api-key-records"
	storagecheck.OK(t, credentials.New(vault).Save(t.Context(), provider.Anthropic, provider.Credential{Mode: provider.APIKey, AccessToken: key}))
	storagecheck.OK(t, os.RemoveAll(v1RecordsVault))
	storagecheck.OK(t, os.MkdirAll(v1RecordsVault, 0755))
	files, err := os.ReadDir(vault)
	storagecheck.OK(t, err)
	for _, f := range files {
		if strings.HasPrefix(f.Name(), ".") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(vault, f.Name()))
		storagecheck.OK(t, err)
		storagecheck.OK(t, os.WriteFile(filepath.Join(v1RecordsVault, f.Name()), data, 0644))
	}
}
