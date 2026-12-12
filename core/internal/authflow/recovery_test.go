package authflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/accessfixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestEventsReplayCursorAndSubscription(t *testing.T) {
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
	info := start(t, f, provider.OpenAI)
	current, events, changed, err := f.m.Events(t.Context(), info.LoginID, 0)
	if err != nil || current.Sequence != 2 || len(events) != 2 ||
		events[0].Info.State != Queued || events[1].Info.State != AwaitingAuthorization {
		t.Fatalf("initial replay: %+v %v", events, err)
	}
	if _, _, _, err := f.m.Events(t.Context(), info.LoginID, 3); !errors.Is(err, ErrInvalid) {
		t.Fatalf("future cursor: %v", err)
	}
	if _, err := f.m.Cancel(t.Context(), info.LoginID); err != nil {
		t.Fatal(err)
	}
	await(t, changed)
	current, events, _, err = f.m.Events(t.Context(), info.LoginID, 2)
	if err != nil || len(events) != 1 || events[0].Sequence != 3 || current.State != Cancelled {
		t.Fatalf("reconnection duplicated or lost events: %+v %v", events, err)
	}
	if err := f.m.Close(); err != nil {
		t.Fatal(err)
	}
	f.m, err = openLogin(t, t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := f.m.Start(t.Context(), "operator", StartRequest{RequestID: "request-openai", Provider: provider.OpenAI})
	if err != nil || retry.LoginID != info.LoginID || retry.State != Cancelled {
		t.Fatalf("durable retry lost: %+v %v", retry, err)
	}
	_, replay, _, err := f.m.Events(t.Context(), info.LoginID, 2)
	if err != nil || len(replay) != 1 || replay[0].Info.State != Cancelled {
		t.Fatalf("durable replay: %+v %v", replay, err)
	}
}

func TestRestartRecoversProvenAccessCommitWithoutExchange(t *testing.T) {
	release := make(chan struct{})
	backend := &fakeBackend{started: make(chan struct{}), release: release}
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: backend})
	info := start(t, f, provider.OpenAI)
	address, state := callbackAddress(t, info)
	callbackStatus(t, f, address, "state="+state+"&code=fixture")
	await(t, backend.started)
	_, _, changed, err := f.m.Events(t.Context(), info.LoginID, 2)
	if err != nil {
		t.Fatal(err)
	}
	db := f.m.store.(*sqlStore).db
	exec := func(q string) {
		t.Helper()
		storagecheck.OK(t, db.Write(t.Context(), func(tx *sql.Tx) error { _, err := tx.Exec(q); return err }))
	}
	exec(`CREATE TRIGGER refuse_completion BEFORE INSERT ON authflow_event WHEN NEW.state='completed' BEGIN SELECT RAISE(ABORT,'fixture failure'); END`)
	close(release)
	await(t, changed)
	if err := f.m.Close(); !errors.Is(err, ErrRecovery) {
		t.Fatalf("fault was not quarantined: %v", err)
	}
	receipt, found, err := f.a.LookupChange(t.Context(), changeID(info.LoginID))
	if err != nil || !found || receipt.Snapshot.Revision != 1 {
		t.Fatalf("access did not commit: %+v %v", receipt, err)
	}
	if err := f.a.Close(); err != nil {
		t.Fatal(err)
	}
	exec(`DROP TRIGGER refuse_completion`)
	f.a, err = accessfixture.Open(t, t.Context(), f.accessConfig)
	if err != nil {
		t.Fatal(err)
	}
	f.config.Access = f.a
	f.m, err = openLogin(t, t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.m.Info(t.Context(), info.LoginID)
	if err != nil || result.State != Completed || result.Result == nil ||
		result.Result.RequestID != changeID(info.LoginID) || backend.exchanges.Load() != 1 || f.v.saves.Load() != 1 {
		t.Fatalf("proven commit was not reconciled: %+v %v", result, err)
	}
}

func TestRestartDoesNotInferCompletionFromCredentialPresence(t *testing.T) {
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
	info := start(t, f, provider.OpenAI)
	if err := f.m.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := f.a.Change(t.Context(), access.ChangeInput{RequestID: "unrelated", Provider: provider.OpenAI,
		Mode: provider.OAuth, Operation: access.Set, Credential: provider.Credential{Mode: provider.OAuth, AccessToken: "unrelated"}})
	if err != nil {
		t.Fatal(err)
	}
	f.m, err = openLogin(t, t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.m.Info(t.Context(), info.LoginID)
	if err != nil || result.State != Interrupted || result.Result != nil || result.AuthorizationURL != "" {
		t.Fatalf("presence silently resumed or completed login: %+v %v", result, err)
	}
}

func TestUnconfirmedAccessMutationRemainsInterruptedAfterRestart(t *testing.T) {
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
	f.v.beforeSave = func(context.Context) error { return errors.New("fixture-vault-secret-error") }
	info := start(t, f, provider.OpenAI)
	address, state := callbackAddress(t, info)
	callbackStatus(t, f, address, "state="+state+"&code=fixture")
	result := waitTerminal(t, f.m, info.LoginID)
	if result.State != Interrupted || result.SanitizedError != "recovery_required" {
		t.Fatalf("unknown effect treated as settled: %+v", result)
	}
	if err := f.m.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.a.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	f.a, err = accessfixture.Open(t, t.Context(), f.accessConfig)
	if err != nil {
		t.Fatal(err)
	}
	f.config.Access = f.a
	f.m, err = openLogin(t, t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	result, err = f.m.Info(t.Context(), info.LoginID)
	if err != nil || result.State != Interrupted || result.SanitizedError != "recovery_required" || result.Result != nil {
		t.Fatalf("unconfirmed effect changed on recovery: %+v %v", result, err)
	}
}

func TestRuntimeDeadlineExpiresLogin(t *testing.T) {
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
	ctx, cancel := context.WithDeadline(context.Background(), time.Unix(1, 0))
	defer cancel()
	f.m.ctx = ctx
	info := start(t, f, provider.OpenAI)
	result := waitTerminal(t, f.m, info.LoginID)
	if result.State != Expired || result.SanitizedError != "expired" || f.v.saves.Load() != 0 {
		t.Fatalf("deadline did not expire login: %+v", result)
	}
	assertCallbackClosed(t, info)
}

func TestMalformedCommittedDataIsPreserved(t *testing.T) {
	for _, mutation := range []string{"truncated", "unknown", "bad-state", "duplicate-key"} {
		t.Run(mutation, func(t *testing.T) {
			f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
			start(t, f, provider.OpenAI)
			if err := f.m.Close(); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(f.config.Directory, stateFile)
			raw := storagecheck.Install(t, "logins.json", path)
			switch mutation {
			case "truncated":
				raw = raw[:len(raw)-1]
			case "unknown":
				raw = append([]byte(`{"unexpected":1,`), raw[1:]...)
			case "bad-state":
				raw = []byte(strings.ReplaceAll(string(raw), `"awaiting_authorization"`, `"completed"`))
			case "duplicate-key":
				raw = append([]byte(`{"version":1,`), raw[1:]...)
			}
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			_, _, err := ReadLegacy(path)
			if !errors.Is(err, ErrRecovery) {
				t.Fatalf("malformed store returned %v", err)
			}
			preserved, err := os.ReadFile(path)
			if err != nil || string(preserved) != string(raw) {
				t.Fatal("malformed evidence was overwritten")
			}
		})
	}
}

func TestReturnedReceiptCannotMutateDurableEvents(t *testing.T) {
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
	info := start(t, f, provider.OpenAI)
	address, state := callbackAddress(t, info)
	callbackStatus(t, f, address, "state="+state+"&code=fixture")
	result := waitTerminal(t, f.m, info.LoginID)
	result.Result.RequestID = "corrupted"
	*result.Result.Snapshot.ExpiresAt = time.Time{}
	again, err := f.m.Info(t.Context(), info.LoginID)
	if err != nil || again.Result.RequestID != changeID(info.LoginID) || again.Result.Snapshot.ExpiresAt.IsZero() {
		t.Fatal("caller mutated retained receipt")
	}
	data, err := json.Marshal(again)
	if err != nil || strings.Contains(string(data), "fixture-access-secret") {
		t.Fatal("public response leaked credential")
	}
}
