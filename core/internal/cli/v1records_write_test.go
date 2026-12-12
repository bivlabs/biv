package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/authflow"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/credentials"
	"github.com/bivlabs/biv/core/internal/desktop/consent"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/spend"
	"github.com/bivlabs/biv/core/internal/ext/trust"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/skills"
	"github.com/bivlabs/biv/core/internal/testdata/saidfixture"
	p "github.com/bivlabs/biv/core/protocol"
)

var v1RecordsFixed = struct {
	thread, session, never, loginRequest string
	site, app                            consent.Subject
	trustSubject                         trust.Subject
	service                              string
}{
	thread: "v1-thread", session: "v1-session", never: "v1-never-set", loginRequest: "v1-login",
	site: consent.Subject{Kind: consent.Site, ID: "https://records.example"}, app: consent.Subject{Kind: consent.App, ID: "com.example.records"},
	trustSubject: trust.Subject{Kind: trust.KindMCPServer, Origin: trust.OriginUser, ID: "records"},
	service:      "records",
}

const v1RecordsWorkspace = "/private/tmp/biv-v1records/work"

func v1RecordsWriteProfile(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ws := v1RecordsWorkspace
	storageOK(t, os.MkdirAll(filepath.Join(ws, ".agents", "skills"), 0700))
	t.Cleanup(func() { storageOK(t, os.RemoveAll(filepath.Dir(ws))) })
	pack := filepath.Join(filepath.Dir(ws), "pack")
	storageOK(t, os.MkdirAll(pack, 0700))
	dir := filepath.Join(t.TempDir(), "profile")
	storageOK(t, os.Mkdir(dir, 0700))
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	release, err := server.LockInstance(dir)
	storageOK(t, err)
	path, err := resolveRuntimeStorage(ctx, dir)
	storageOK(t, err)
	s, err := openRuntimeState(ctx, dir, path, backends(nil))
	storageOK(t, err)
	v1RecordsWriteMemory(t, ctx, s.engine.Memory.(*memory.Store), ws)
	v1RecordsWriteRoster(t, ctx, s.engine.Roster)
	storageOK(t, s.engine.Quota.Record(quota.Status{Provider: "openai", Auth: "oauth", BindingID: "v1-binding", Source: "response",
		ObservedAt: time.Now().UTC(), Windows: []quota.Window{{Name: "five_hour", UsedPercent: 12.5, Minutes: 300}, {Name: "seven_day", UsedPercent: 40, Minutes: 10080}}}))
	_, err = s.engine.Drafts.Put(ctx, drafts.Change{Key: drafts.Key{Workspace: ws, SessionID: v1RecordsFixed.session}, RequestID: "v1-draft", Text: "a saved draft"})
	storageOK(t, err)
	for subject, decision := range map[consent.Subject]consent.Decision{v1RecordsFixed.site: consent.Allow, v1RecordsFixed.app: consent.Deny} {
		storageOK(t, s.engine.Consent.Set(ctx, consent.Record{Subject: subject}, decision))
	}
	_, err = s.engine.Skills.AddPackRoot(ctx, pack)
	storageOK(t, err)
	_, err = s.engine.Skills.DecideFolderSkills(ctx, ws, skills.FolderAllowed)
	storageOK(t, err)
	storageOK(t, s.engine.Skills.SetPluginRoot(ctx, "", "records", pack))
	_, err = s.route.Enable(ctx, "/usr/bin/false", true)
	storageOK(t, err)
	v1RecordsWriteExtensions(t, ctx, s, ws, dir)
	v1RecordsWriteAccounts(t, ctx, s)
	v1RecordsWriteUpload(t, ctx, s, dir, ws)
	snapshot := filepath.Join(t.TempDir(), "state.sqlite")
	storageOK(t, s.db.SnapshotInto(ctx, snapshot))
	storageOK(t, s.close())
	storageOK(t, release())
	storageOK(t, os.RemoveAll(v1RecordsProfile))
	storageOK(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), "state.sqlite") || strings.HasSuffix(d.Name(), "lock") || d.Type()&fs.ModeSocket != 0 {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		return v1RecordsCopy(p, filepath.Join(v1RecordsProfile, rel))
	}))
	rel, err := filepath.Rel(dir, path)
	storageOK(t, err)
	storageOK(t, v1RecordsCopy(snapshot, filepath.Join(v1RecordsProfile, rel)))
	v1RecordsWriteDeliveries(t)
}

func v1RecordsWriteDeliveries(t *testing.T) {
	t.Helper()
	const builder = "../../../internal/activation/testdata/v1records"
	storageOK(t, os.MkdirAll(builder, 0755))
	data := "/private/tmp/biv-v1records/data"
	folder, err := filepath.EvalSymlinks(t.TempDir())
	storageOK(t, err)
	for name, socket := range map[string]string{"client.json": "core.sock", "management.json": "core.sock",
		"rpc-client.json": "core-rpc.sock", "rpc-management.json": "core-rpc.sock"} {
		out := filepath.Join(folder, name)
		storageOK(t, writeDelivery(out, filepath.Join(data, socket), "fixture"+"-capability-"+strings.TrimSuffix(name, ".json")))
		storageOK(t, v1RecordsCopy(out, filepath.Join(builder, name)))
	}
}

func v1RecordsCopy(from, to string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0755); err != nil {
		return err
	}
	return os.WriteFile(to, data, 0644)
}

func v1RecordsWriteMemory(t *testing.T, ctx context.Context, m *memory.Store, ws string) {
	t.Helper()
	operator := memory.Origin{Kind: "operator"}
	_, err := m.Apply(ctx, memory.Change{Key: memory.Key{Scope: "user", ID: "v1-note"}, RequestID: "v1-note", Content: "A user note."}, operator)
	storageOK(t, err)
	gone, err := m.Apply(ctx, memory.Change{Key: memory.Key{Scope: "user", ID: "v1-erased"}, RequestID: "v1-erased", Content: "A note to erase."}, operator)
	storageOK(t, err)
	quote := "Keep the replies short."
	typed, err := m.Apply(ctx, memory.Change{Key: memory.Key{Scope: "workspace", Workspace: ws, ID: "preference-replies"}, RequestID: "v1-typed",
		Content: "The project prefers short replies.", Metadata: &memory.Metadata{V: memory.TypedVersion, Type: "preference",
			UID: "m-aaaaaaaaaaaaaaaaaaaa", Project: "p-aaaaaaaaaaaaaaaa", Kind: "explicit", State: "active", Reason: "said in the conversation",
			Sources: []memory.Source{{Workspace: ws, RunID: "v1-run", Sequence: 3, SHA256: strings.Repeat("b", 64), Quote: quote,
				Start: 0, End: len([]rune(quote)), Speaker: "owner"}}}}, memory.Origin{Kind: "memory_policy", RunID: "v1-run"})
	storageOK(t, err)
	_, err = m.ApplyControl(ctx, memory.ControlRecord{Version: 1, Change: memory.ControlChange{ControlKey: memory.ControlKey{Workspace: ws,
		SessionID: v1RecordsFixed.session}, RequestID: "v1-off", Mode: memory.MemoryOff}, MemoryScope: "all",
		Cutoffs: []memory.SourceCutoff{{RunID: "v1-run", Through: 5}}, Inputs: []memory.ExcludedInput{{RequestID: "v1-queued", SHA256: strings.Repeat("c", 64)}}})
	storageOK(t, err)
	source := typed.Metadata.Sources[0]
	sum := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
	_, err = m.ApplyApplicability(ctx, memory.ApplicabilityRecord{Version: 1, ID: sum("v1-family"), RequestID: "v1-applies", Action: "declare",
		Basis: "owner_declaration", Scope: "user", Workspace: ws, SessionID: v1RecordsFixed.session, Digest: sum("preview"), RequestDigest: sum("request"),
		Evidence: []memory.ApplicabilityBasis{{Key: typed.Key, UID: typed.Metadata.UID, Project: typed.Metadata.Project, NoteRevision: typed.Revision,
			Sources: []memory.ApplicabilitySource{{Workspace: source.Workspace, RunID: source.RunID, Sequence: source.Sequence, SHA256: source.SHA256,
				Start: source.Start, End: source.End, Speaker: source.Speaker, QuoteSHA256: sum(source.Quote)}}}}})
	storageOK(t, err)
	_, err = m.Erase(ctx, memory.EraseRequest{Keys: []memory.Key{gone.Key}, RequestID: "v1-erase", Origin: memory.Origin{Kind: "owner"}})
	storageOK(t, err)
}

func v1RecordsWriteRoster(t *testing.T, ctx context.Context, r *modelroster.SQLStore) {
	t.Helper()
	doc := modelroster.Empty()
	doc.Providers["openai"] = []string{"gpt-records", "gpt-records-mini"}
	doc.Providers["anthropic"] = []string{"claude-records"}
	_, err := r.Put(ctx, doc)
	storageOK(t, err)
	main := modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-records"}
	_, err = r.SetDefault(ctx, &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "gpt-records", Effort: "high"})
	storageOK(t, err)
	_, err = r.SetSlots(ctx, []modelroster.Slot{{Name: "records", Primary: main,
		Fallback: &modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-records"}, SwitchAt: 10, StopAt: 2}})
	storageOK(t, err)
	_, err = r.SelectSlot(ctx, "v1-caller", "v1-select", strings.Repeat("d", 64), "records", main)
	storageOK(t, err)
	_, err = r.SetLanguageOnce(ctx, "en", "v1-language")
	storageOK(t, err)
	storageOK(t, r.SetLanguage(ctx, "ko"))
	storageOK(t, r.SetPicturesLocal(ctx, true))
	catalog := func(context.Context) (map[string]json.RawMessage, bool) {
		return map[string]json.RawMessage{"gpt-records": json.RawMessage(`{}`), "gpt-records-mini": json.RawMessage(`{}`)}, true
	}
	efforts := func(context.Context, string, string) ([]string, bool) { return []string{"low", "medium", "high"}, true }
	for i, ask := range []modelroster.Ask{{Model: "gpt-records-mini", Scope: "conversation"}, {Effort: "medium", Scope: "always"},
		{Effort: "low", Scope: "conversation"}, {Switch: modelroster.SwitchAllow, Scope: "always"}, {Switch: modelroster.SwitchStop, Scope: "conversation"}} {
		got, err := r.Choose(ctx, modelroster.ChoiceInput{Ask: ask, Key: fmt.Sprintf("v1-choice-%d", i), Thread: v1RecordsFixed.thread,
			Current: main, Catalog: catalog, Efforts: efforts})
		storageOK(t, err)
		if got.Result != "changed" {
			t.Fatalf("choice %d: %+v", i, got)
		}
	}
}

func v1RecordsWriteExtensions(t *testing.T, ctx context.Context, s *runtimeState, ws, dir string) {
	t.Helper()
	store, err := trust.OpenSQL(ctx, s.db)
	storageOK(t, err)
	print, err := trust.DefinitionFingerprint(json.RawMessage(`{"command":"records"}`))
	storageOK(t, err)
	storageOK(t, store.Decide(ctx, v1RecordsFixed.trustSubject, "", print, trust.Allowed))
	ledger, err := spend.Open(ctx, s.db, time.Now, time.UTC)
	storageOK(t, err)
	_, err = ledger.SetLimit(ctx, v1RecordsFixed.service, &spend.Amount{Micros: 5_000_000, Currency: "USD"},
		[]spend.Amount{{Micros: 250_000, Currency: "USD"}})
	storageOK(t, err)
	charge, err := ledger.Reserve(ctx, v1RecordsFixed.service, "lookup", "v1-call", &spend.Amount{Micros: 250_000, Currency: "USD"})
	storageOK(t, err)
	storageOK(t, ledger.Settle(ctx, charge, &spend.Amount{Micros: 200_000, Currency: "USD"}))
	scope := extport.Scope{Thread: v1RecordsFixed.thread, Workspace: ws, DataDir: dir, Write: true}
	_, _, err = s.extensions.Offer(ctx, scope, "")
	storageOK(t, err)
	plugin := filepath.Join(filepath.Dir(ws), "plugin")
	storageOK(t, os.MkdirAll(plugin, 0700))
	storageOK(t, os.WriteFile(filepath.Join(plugin, "plugin.json"), []byte(`{"$schema": "https://agent-plugins.org/schemas/1.0.0/plugin.schema.json",
  "name": "records", "version": "1.0.0", "description": "Records"}`), 0600))
	args, err := json.Marshal(map[string]string{"Source": plugin})
	storageOK(t, err)
	_, err = s.extensions.Manage(ctx, scope, provider.ToolCall{ID: "v1-plugin", Name: "add_plugin", Arguments: args})
	storageOK(t, err)
}

func v1RecordsWriteUpload(t *testing.T, ctx context.Context, s *runtimeState, dir, ws string) {
	t.Helper()
	e, err := core.New(ctx, core.Config{Directory: dir, Credentials: s.auth, State: s.engine})
	storageOK(t, err)
	defer func() { storageOK(t, e.Close()) }()
	uploads, err := service.NewUploads(ctx, service.NewThreads(e, present.English), s.db)
	storageOK(t, err)
	var picture bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(1, 1, color.RGBA{R: 200, A: 255})
	storageOK(t, png.Encode(&picture, img))
	sum := sha256.Sum256(picture.Bytes())
	q := p.BlobUploadParams{RequestKey: "v1-upload", Type: "image/png", Size: int64(picture.Len()), SHA256: fmt.Sprintf("%x", sum), Last: true}
	who := saidfixture.Owner(t)
	m, done, release, err := uploads.Claim(ctx, who, q)
	storageOK(t, err)
	if done {
		t.Fatal("a new upload reported done")
	}
	defer release()
	storageOK(t, uploads.Finish(ctx, who, ws, q, picture.Bytes(), map[string]string{m.Key: m.Digest}))
}

func v1RecordsWriteAccounts(t *testing.T, ctx context.Context, s *runtimeState) {
	t.Helper()
	key := "fixture" + "-api-key-records"
	_, err := s.auth.Change(ctx, access.ChangeInput{RequestID: "v1-key", Operation: access.Set, Provider: provider.Anthropic, Mode: provider.APIKey,
		Credential: provider.Credential{Mode: provider.APIKey, AccessToken: key}})
	storageOK(t, err)
	_, err = s.auth.Change(ctx, access.ChangeInput{RequestID: "v1-key-gone", Operation: access.Delete, Provider: provider.OpenAI, Mode: provider.APIKey})
	storageOK(t, err)
	login, err := s.logins.Start(ctx, "screen", authflow.StartRequest{RequestID: v1RecordsFixed.loginRequest, Provider: provider.OpenAI})
	storageOK(t, err)
	if !login.State.Terminal() {
		_, err = s.logins.Cancel(ctx, login.LoginID)
		storageOK(t, err)
	}
}

func v1RecordsRead(t *testing.T, ctx context.Context, dir string, s *runtimeState) v1RecordsStateReading {
	t.Helper()
	var r v1RecordsStateReading
	ws := v1RecordsWorkspace
	m := s.engine.Memory.(*memory.Store)
	records, err := m.Records()
	storageOK(t, err)
	r.MemoryRecords = len(records)
	for _, key := range []memory.Key{{Scope: "user", ID: "v1-note"}, {Scope: "user", ID: "v1-erased"}, {Scope: "workspace", Workspace: ws, ID: "preference-replies"}} {
		e, err := m.Get(key)
		storageOK(t, err)
		r.MemoryNotes = append(r.MemoryNotes, v1RecordsNote{Key: e.Key, Revision: e.Revision, Erased: e.Erased})
	}
	control, err := m.Control(memory.ControlKey{Workspace: ws, SessionID: v1RecordsFixed.session})
	storageOK(t, err)
	r.MemoryControl = control.Receipt.ControlState
	never, err := m.Control(memory.ControlKey{Workspace: ws, SessionID: v1RecordsFixed.never})
	storageOK(t, err)
	r.MemoryNeverSet = never.Receipt.ControlState
	forgotten, err := m.Forgotten()
	storageOK(t, err)
	r.MemoryForgotten = len(forgotten)
	applies, err := m.ApplicabilitySnapshot()
	storageOK(t, err)
	r.Applicability = len(applies.Decisions)
	roster := s.engine.Roster
	r.Roster, err = roster.Selection(ctx)
	storageOK(t, err)
	r.Language, err = roster.Language(ctx)
	storageOK(t, err)
	r.PicturesLocal, err = roster.PicturesLocal(ctx)
	storageOK(t, err)
	r.PlanSwitch, err = roster.PlanSwitch(v1RecordsFixed.thread)
	storageOK(t, err)
	r.Effort, err = roster.EffortIntent(v1RecordsFixed.thread)
	storageOK(t, err)
	r.Route, err = roster.ConversationRoute(v1RecordsFixed.thread)
	storageOK(t, err)
	r.Quota, err = s.engine.Quota.List()
	storageOK(t, err)
	r.Draft, err = s.engine.Drafts.Get(ctx, drafts.Key{Workspace: ws, SessionID: v1RecordsFixed.session})
	storageOK(t, err)
	for _, subject := range []consent.Subject{v1RecordsFixed.site, v1RecordsFixed.app} {
		c, err := s.engine.Consent.Get(ctx, subject)
		storageOK(t, err)
		r.Consent = append(r.Consent, c.Decision)
	}
	r.Packs, err = s.engine.Skills.PackRoots()
	storageOK(t, err)
	settings, err := claudecode.OpenSQL(ctx, s.db)
	storageOK(t, err)
	r.ClaudeCode, err = settings.Read(ctx)
	storageOK(t, err)
	store, err := trust.OpenSQL(ctx, s.db)
	storageOK(t, err)
	list, err := store.List(ctx)
	storageOK(t, err)
	for _, rec := range list {
		r.Trust = append(r.Trust, v1RecordsTrust{Kind: rec.Kind, Origin: rec.Origin, ID: rec.ID, Fingerprint: rec.Fingerprint, Decision: rec.Decision})
	}
	ledger, err := spend.Open(ctx, s.db, time.Now, time.UTC)
	storageOK(t, err)
	r.Spend, err = ledger.Status(ctx, v1RecordsFixed.service)
	storageOK(t, err)
	r.Spend.SpentToday = nil
	for _, name := range []provider.Name{provider.OpenAI, provider.Anthropic} {
		snap, err := s.auth.Status(ctx, name, provider.APIKey)
		storageOK(t, err)
		r.Access = append(r.Access, v1RecordsAccess{Provider: name, Mode: provider.APIKey, Configured: snap.Configured, Revision: snap.Revision, AuthState: snap.AuthState})
	}
	r.Vault = map[string]bool{}
	vault := credentials.New(filepath.Join(dir, "credentials"))
	for _, name := range []provider.Name{provider.OpenAI, provider.Anthropic} {
		r.Vault[string(name)], err = vault.Configured(name, provider.APIKey)
		storageOK(t, err)
	}
	return r
}
