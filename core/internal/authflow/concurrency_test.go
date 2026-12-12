package authflow

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestConcurrentRetriesKeepOneIdentityAndTerminalReceipt(t *testing.T) {
	backend := &fakeBackend{}
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: backend})
	request := StartRequest{RequestID: "stable", Provider: provider.OpenAI}
	type outcome struct {
		info Info
		err  error
	}
	results := make(chan outcome, 24)
	var workers sync.WaitGroup
	for range 24 {
		workers.Go(func() {
			info, err := f.m.Start(t.Context(), "operator", request)
			results <- outcome{info, err}
		})
	}
	workers.Wait()
	close(results)
	var first Info
	for result := range results {
		if result.err != nil {
			t.Fatal(result.err)
		}
		if first.LoginID == "" {
			first = result.info
		}
		if result.info.LoginID != first.LoginID {
			t.Fatal("concurrent retry created another login")
		}
	}
	if backend.begins.Load() != 1 {
		t.Fatal("retry repeated BeginOAuth")
	}
	cancelled, err := f.m.Cancel(t.Context(), first.LoginID)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := f.m.Start(t.Context(), "operator", request)
	if err != nil || retry.LoginID != cancelled.LoginID || retry.State != Cancelled {
		t.Fatalf("terminal retry changed identity: %+v %v", retry, err)
	}
	request.ExpectedAuthRevision = 1
	if _, err := f.m.Start(t.Context(), "operator", request); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed request: %v", err)
	}
	request.ExpectedAuthRevision, request.ClientID = 0, "spoofed"
	if _, err := f.m.Start(t.Context(), "operator", request); !errors.Is(err, ErrInvalid) {
		t.Fatalf("spoofed identity: %v", err)
	}
}

func TestSameProviderExcludedWhileDifferentProviderCompletes(t *testing.T) {
	blocked := &fakeBackend{started: make(chan struct{}), release: make(chan struct{})}
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: blocked, provider.Anthropic: &fakeBackend{}})
	first := start(t, f, provider.OpenAI)
	address, state := callbackAddress(t, first)
	callbackStatus(t, f, address, "state="+state+"&code=fixture")
	await(t, blocked.started)
	if _, err := f.m.Start(t.Context(), "other-client", StartRequest{RequestID: "other", Provider: provider.OpenAI}); !errors.Is(err, ErrActive) {
		t.Fatalf("same provider replacement allowed: %v", err)
	}
	second := start(t, f, provider.Anthropic)
	address, state = callbackAddress(t, second)
	callbackStatus(t, f, address, "state="+state+"&code=fixture")
	if result := waitTerminal(t, f.m, second.LoginID); result.State != Completed {
		t.Fatalf("other provider blocked: %+v", result)
	}
	if _, err := f.m.Cancel(t.Context(), first.LoginID); err != nil {
		t.Fatal(err)
	}
}

func TestCancelledLateExchangeCannotSave(t *testing.T) {
	release := make(chan struct{})
	backend := &fakeBackend{started: make(chan struct{}), release: release, ignoreCancel: true}
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: backend})
	defer close(release)
	info := start(t, f, provider.OpenAI)
	address, state := callbackAddress(t, info)
	callbackStatus(t, f, address, "state="+state+"&code=fixture")
	await(t, backend.started)
	result, err := f.m.Cancel(t.Context(), info.LoginID)
	if err != nil || result.State != Cancelled {
		t.Fatalf("cancel failed: %+v %v", result, err)
	}
	assertCallbackClosed(t, info)
	next, err := f.m.Start(t.Context(), "operator", StartRequest{RequestID: "next", Provider: provider.OpenAI})
	if err != nil || next.State != AwaitingAuthorization {
		t.Fatalf("cancel did not release provider: %+v %v", next, err)
	}
	t.Cleanup(func() {
		if err := f.m.Close(); err != nil {
			t.Error(err)
		}
		if f.v.saves.Load() != 0 {
			t.Error("late exchange persisted a credential")
		}
	})
}

func TestCompletionRechecksRevisionAndActiveUses(t *testing.T) {
	for _, inUse := range []bool{false, true} {
		t.Run(map[bool]string{false: "revision", true: "active-use"}[inUse], func(t *testing.T) {
			release := make(chan struct{})
			backend := &fakeBackend{started: make(chan struct{}), release: release}
			f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: backend})
			expected := uint64(0)
			if inUse {
				_, err := f.a.Change(t.Context(), access.ChangeInput{RequestID: "seed", Provider: provider.OpenAI,
					Mode: provider.OAuth, Operation: access.Set, Credential: provider.Credential{Mode: provider.OAuth, AccessToken: "seed"}})
				if err != nil {
					t.Fatal(err)
				}
				expected = 1
			}
			info, err := f.m.Start(t.Context(), "operator", StartRequest{RequestID: "race", Provider: provider.OpenAI, ExpectedAuthRevision: expected})
			if err != nil {
				t.Fatal(err)
			}
			address, state := callbackAddress(t, info)
			callbackStatus(t, f, address, "state="+state+"&code=fixture")
			await(t, backend.started)
			want := "revision_conflict"
			if inUse {
				_, done, err := f.a.Acquire(t.Context(), provider.OpenAI, provider.OAuth, "")
				if err != nil {
					t.Fatal(err)
				}
				defer done()
				want = "auth_in_use"
			} else {
				_, err := f.a.Change(t.Context(), access.ChangeInput{RequestID: "logout", Provider: provider.OpenAI,
					Mode: provider.OAuth, Operation: access.Delete})
				if err != nil {
					t.Fatal(err)
				}
			}
			close(release)
			result := waitTerminal(t, f.m, info.LoginID)
			if result.State != Failed || result.SanitizedError != want {
				t.Fatalf("completion ignored boundary: %+v", result)
			}
			saved, err := f.a.Status(t.Context(), provider.OpenAI, provider.OAuth)
			if err != nil || saved.Revision != 1 || saved.Configured != inUse {
				t.Fatalf("credential changed: %+v %v", saved, err)
			}
		})
	}
}

func TestCancellationRacingProvenCommitReportsCompleted(t *testing.T) {
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
	entered, release := make(chan struct{}), make(chan struct{})
	f.v.beforeSave = func(ctx context.Context) error {
		close(entered)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	info := start(t, f, provider.OpenAI)
	address, state := callbackAddress(t, info)
	callbackStatus(t, f, address, "state="+state+"&code=fixture")
	await(t, entered)
	result := make(chan Info, 1)
	cancelErr := make(chan error, 1)
	go func() {
		got, err := f.m.Cancel(t.Context(), info.LoginID)
		result <- got
		cancelErr <- err
	}()
	close(release)
	select {
	case got := <-result:
		if err := <-cancelErr; err != nil || got.State != Completed || got.Result == nil {
			t.Fatalf("cancellation misreported a committed effect: %+v %v", got, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not settle")
	}
}

func TestCloseStopsListenersAndExchange(t *testing.T) {
	backend := &fakeBackend{started: make(chan struct{}), release: make(chan struct{})}
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: backend})
	info := start(t, f, provider.OpenAI)
	address, state := callbackAddress(t, info)
	callbackStatus(t, f, address, "state="+state+"&code=fixture")
	await(t, backend.started)
	if err := f.m.Close(); err != nil {
		t.Fatal(err)
	}
	assertCallbackClosed(t, info)
	if f.v.saves.Load() != 0 {
		t.Fatal("Close allowed exchange to save")
	}
	reopened, err := openLogin(t, t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	f.m = reopened
	result, err := f.m.Info(t.Context(), info.LoginID)
	if err != nil || result.State != Interrupted {
		t.Fatalf("shutdown receipt lost: %+v %v", result, err)
	}
}
