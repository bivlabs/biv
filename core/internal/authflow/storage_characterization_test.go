package authflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

type loginFixture struct {
	generation storagecheck.Generation
	load       func() (metadataStore, diskData)
	boot       func() *fixture
}

type loginFactory func(*testing.T, bool) loginFixture

func runStorageSuite(t *testing.T, open loginFactory) {
	t.Run("recovery", func(t *testing.T) { checkLoginRecovery(t, open) })
	t.Run("exchange", func(t *testing.T) { checkLoginExchangeSecrets(t, open) })
}

func checkLoginRecovery(t *testing.T, open loginFactory) {
	storage := open(t, true)
	g := storage.generation
	s, data := storage.load()
	const id = "1111111111111111111111111111111111111111111111111111111111111111"
	if len(data.Records) != 1 {
		t.Fatal("did not load the seeded login")
	}
	login := provider.Login{State: "fixture-state-only", Verifier: "fixture-verifier-only",
		URL: "https://fixture.invalid/authorize?state=fixture-state-only"}
	live := &Manager{store: s, transactions: map[string]*transaction{id: {record: data.Records[id], login: login}}}
	storagecheck.OK(t, live.persistLocked())
	if !bytes.Equal(g.Read(), g.Original) {
		t.Fatal("publishing an awaiting login changed its sanitized record")
	}
	storagecheck.OK(t, s.close())
	f := storage.boot()
	info, events, _, err := f.m.Events(t.Context(), id, 0)
	storagecheck.OK(t, err)
	view, err := f.m.Info(t.Context(), id)
	storagecheck.OK(t, err)
	retry, err := f.m.Start(t.Context(), "screen", StartRequest{RequestID: "start", Provider: provider.OpenAI})
	storagecheck.OK(t, err)
	views := map[string]any{"info": view, "events": events, "cursor_info": info, "retry": retry}
	public, err := json.Marshal(views)
	storagecheck.OK(t, err)
	raw := g.Read()
	for _, field := range []string{`"access_token":`, `"refresh_token":`, `"code":`, `"authorization_url":`, `"verifier":`, login.State, login.Verifier, login.URL} {
		if bytes.Contains(raw, []byte(field)) || bytes.Contains(public, []byte(field)) {
			t.Fatal("secret field exposed by recovered login")
		}
	}
	storagecheck.Golden(t, views)
	if bytes.Equal(raw, g.Original) || info.State != Interrupted {
		t.Fatal("no durable interruption")
	}
	g.Restore()
	if err := f.m.store.save(data); !errors.Is(err, ErrRecovery) {
		t.Fatalf("external generation changed: %v", err)
	}
	if !bytes.Equal(g.Read(), g.Original) {
		t.Fatal("external generation overwritten")
	}
}

func checkLoginExchangeSecrets(t *testing.T, open loginFactory) {
	for _, outcome := range []string{"success", "failure"} {
		t.Run(outcome, func(t *testing.T) {
			storage := open(t, false)
			f := storage.boot()
			raw, err := os.ReadFile("testdata/storage/logins.json")
			storagecheck.OK(t, err)
			var input diskData
			storagecheck.OK(t, json.Unmarshal(raw, &input))
			const id = "1111111111111111111111111111111111111111111111111111111111111111"
			login := provider.Login{State: "fixture-state-only", Verifier: "fixture-verifier-only",
				URL: "https://fixture.invalid/authorize?state=fixture-state-only"}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			tx := &transaction{record: input.Records[id], login: login, ctx: ctx, cancel: cancel, changed: make(chan struct{})}
			f.m.transactions[id] = tx
			storagecheck.OK(t, f.m.transitionLocked(tx, Exchanging, ""))
			const code = "fixture-callback-only"
			cred := provider.Credential{Mode: provider.OAuth, AccessToken: "fixture-token-only", RefreshToken: "fixture-refresh-only"}
			var exchangeErr error
			want := Completed
			if outcome == "failure" {
				want = Failed
				exchangeErr = errors.New("invalid callback code: " + code)
			}
			f.m.finish(tx, cred, exchangeErr)
			current, events, _, err := f.m.Events(t.Context(), id, 0)
			storagecheck.OK(t, err)
			if current.State != want {
				t.Fatalf("exchange ended in %s, want %s", current.State, want)
			}
			public, err := json.Marshal([]any{current, events})
			storagecheck.OK(t, err)
			logins := storage.generation.Read()
			control, err := os.ReadFile(filepath.Join(f.accessConfig.Directory, "auth-state.json"))
			storagecheck.OK(t, err)
			for _, secret := range []string{cred.AccessToken, cred.RefreshToken, code, login.URL, login.State, login.Verifier} {
				for _, data := range [][]byte{logins, control, public} {
					if bytes.Contains(data, []byte(secret)) {
						t.Fatal("exchange secret exposed in durable metadata or terminal view")
					}
				}
			}
		})
	}
}
