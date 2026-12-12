package authflow

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCallbackRejectsInvalidStateAndCodeBeforeOneExchange(t *testing.T) {
	release := make(chan struct{})
	backend := &fakeBackend{started: make(chan struct{}), release: release}
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: backend})
	info := start(t, f, provider.OpenAI)
	address, state := callbackAddress(t, info)
	for _, query := range []string{
		"state=wrong&code=fixture-code", "code=fixture-code", "state=" + state,
		"state=" + state + "&state=" + state + "&code=fixture-code",
		"state=" + state + "&code=first&code=second", "state=" + state + "&code=",
		"state=" + state + "&code=fixture-code&error=denied", "state=" + state + "&code=code%23injected",
		"state=" + state + "&code=%zz", "state=" + state + "&error=a&error=b",
	} {
		if status := callbackStatus(t, f, address, query); status != 400 {
			t.Fatalf("invalid callback returned %d", status)
		}
	}
	if backend.exchanges.Load() != 0 {
		t.Fatal("invalid callback reached exchange")
	}
	status := callbackStatus(t, f, address, "state="+state+"&code=fixture-code")
	if status != 200 {
		t.Fatalf("valid callback returned %d", status)
	}
	await(t, backend.started)
	if status := callbackStatus(t, f, address, "state="+state+"&code=second-code"); status != 409 {
		t.Fatalf("duplicate callback returned %d", status)
	}
	close(release)
	result := waitTerminal(t, f.m, info.LoginID)
	if result.State != Completed || result.Result == nil || result.Result.Snapshot.Revision != 1 ||
		backend.exchanges.Load() != 1 || f.v.saves.Load() != 1 {
		t.Fatalf("callback did not commit exactly once: %+v", result)
	}
}

func TestProviderCodeShapeAndDurableSecretExclusion(t *testing.T) {
	for _, name := range []provider.Name{provider.OpenAI} {
		t.Run(string(name), func(t *testing.T) {
			backend := &fakeBackend{received: make(chan string, 1)}
			f := newFixture(t, map[provider.Name]provider.Backend{name: backend})
			info := start(t, f, name)
			address, state := callbackAddress(t, info)
			f.m.mu.Lock()
			verifier := f.m.transactions[info.LoginID].login.Verifier
			f.m.mu.Unlock()
			if status := callbackStatus(t, f, address, "state="+state+"&code=fixture-code-secret"); status != 200 {
				t.Fatalf("callback returned %d", status)
			}
			result := waitTerminal(t, f.m, info.LoginID)
			if result.State != Completed || result.AuthorizationURL != "" {
				t.Fatalf("unexpected outcome: %+v", result)
			}
			expected := "fixture-code-secret"
			select {
			case code := <-backend.received:
				if code != expected {
					t.Fatal("adapter received incorrect validated code shape")
				}
			default:
				t.Fatal("adapter did not receive code")
			}
			if err := filepath.WalkDir(f.root, func(path string, entry os.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if entry.IsDir() {
					return nil
				}
				raw, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				for _, secret := range []string{"fixture-code-secret", "fixture-access-secret", "fixture-refresh-secret", verifier, state} {
					if strings.Contains(string(raw), secret) {
						t.Fatalf("secret persisted in %s", filepath.Base(path))
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestExchangeErrorsAndDenialsAreSanitized(t *testing.T) {
	for _, denial := range []bool{false, true} {
		t.Run(map[bool]string{false: "exchange", true: "denial"}[denial], func(t *testing.T) {
			const marker = "fixture_cb/private+99"
			forms := []string{marker, url.QueryEscape(marker), base64.StdEncoding.EncodeToString([]byte(marker)), base64.RawURLEncoding.EncodeToString([]byte(marker))}
			backend := &fakeBackend{exchangeError: errors.New(strings.Join(forms, " ")), received: make(chan string, 1)}
			f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: backend})
			info := start(t, f, provider.OpenAI)
			address, state := callbackAddress(t, info)
			q := url.Values{"state": {state}, "code": {marker}}
			if denial {
				q.Del("code")
				q.Set("error", "fixture_private_reason")
				q.Set("error_description", strings.Join(forms, " "))
			}
			w := httptest.NewRecorder()
			f.m.transactions[info.LoginID].server.Handler.ServeHTTP(w, httptest.NewRequest("GET", address+"?"+q.Encode(), nil))
			if w.Code != 200 {
				t.Fatal("callback rejected")
			}
			result := waitTerminal(t, f.m, info.LoginID)
			want := "exchange_failed"
			if denial {
				want = "authorization_error"
			} else if backend.exchanges.Load() != 1 || <-backend.received != marker {
				t.Fatal("exchange did not receive the private code")
			}
			if result.State != Failed || result.SanitizedError != want || f.v.saves.Load() != 0 {
				t.Fatal("wrong failure state")
			}
			f.m.mu.Lock()
			data, err := f.m.store.load()
			f.m.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(data)
			if err != nil {
				t.Fatal(err)
			}
			for _, form := range append(forms, "fixture_private_reason") {
				if strings.Contains(w.Body.String(), form) || strings.Contains(string(raw), form) {
					t.Fatal("callback data reached the page or durable receipt")
				}
			}
		})
	}
}

func TestCallbackRecordsProviderReason(t *testing.T) {
	for _, tc := range []struct{ code, reason, page string }{
		{"access_denied", "authorization_denied", pageCancelled},
		{"invalid_request", "authorization_error:invalid_request", pageFailed},
		{strings.Repeat("a0", 20), "authorization_error", pageFailed},
		{"bad.code", "authorization_error", pageFailed},
		{"Invalid", "authorization_error", pageFailed},
		{strings.Repeat("a", 41), "authorization_error", pageFailed},
	} {
		t.Run(tc.code, func(t *testing.T) {
			f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
			info := start(t, f, provider.OpenAI)
			address, state := callbackAddress(t, info)
			q := url.Values{"state": {state}, "error": {tc.code}, "error_description": {"private-description"}}
			w := httptest.NewRecorder()
			f.m.transactions[info.LoginID].server.Handler.ServeHTTP(w, httptest.NewRequest("GET", address+"?"+q.Encode(), nil))
			if w.Code != 200 || pageState(t, w.Header(), w.Body.String(), "en") != tc.page {
				t.Fatalf("wrong callback page: %d", w.Code)
			}
			f.m.mu.Lock()
			defer f.m.mu.Unlock()
			data, err := f.m.store.load()
			if err != nil {
				t.Fatal(err)
			}
			saved := data.Records[info.LoginID].Info
			raw, err := json.Marshal(data)
			if err != nil || saved.State != Failed || saved.SanitizedError != tc.reason ||
				strings.Contains(string(raw), "private-description") {
				t.Fatal("wrong durable callback outcome")
			}
		})
	}
}

func TestLegacyCallbackReasonReopensWithoutPrivateSuffix(t *testing.T) {
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
	info := start(t, f, provider.OpenAI)
	address, state := callbackAddress(t, info)
	f.m.transactions[info.LoginID].server.Handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", address+"?state="+state+"&error=access_denied", nil))
	f.m.mu.Lock()
	data, err := f.m.store.load()
	if err == nil {
		record := data.Records[info.LoginID]
		record.Info.SanitizedError = "authorization_error:old_private_identifier"
		record.Events[len(record.Events)-1].Info.SanitizedError = record.Info.SanitizedError
		data.Records[info.LoginID] = record
		err = f.m.store.save(data)
	}
	f.m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.m.Close(); err != nil {
		t.Fatal(err)
	}
	manager, err := openLogin(t, t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	got, events, _, err := manager.Events(t.Context(), info.LoginID, 0)
	if err != nil || len(events) == 0 || got.State != Failed || got.SanitizedError != "authorization_error" ||
		events[len(events)-1].Info.SanitizedError != got.SanitizedError {
		t.Fatal("old receipt did not reopen as a safe failure")
	}
}

func TestObserverCancellationDoesNotCancelLogin(t *testing.T) {
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
	ctx, cancel := context.WithCancel(t.Context())
	info, err := f.m.Start(ctx, "operator", StartRequest{RequestID: "observer", Provider: provider.OpenAI})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := f.m.Info(ctx, info.LoginID); !errors.Is(err, context.Canceled) {
		t.Fatalf("observer cancellation: %v", err)
	}
	address, state := callbackAddress(t, info)
	callbackStatus(t, f, address, "state="+state+"&code=fixture")
	if result := waitTerminal(t, f.m, info.LoginID); result.State != Completed {
		t.Fatalf("observer cancelled transaction: %+v", result)
	}
}
