package core_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/openai"
)

type modelThrottleTransport struct {
	t     *testing.T
	calls atomic.Int32
}

func (s *modelThrottleTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if response, ok := noModelRecord(r); ok {
		return response, nil
	}
	if r.URL.Host != "api.openai.com" || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer fixture" {
		s.t.Error("fixture reached a different provider, auth mode or operation")
	}
	s.calls.Add(1)
	return &http.Response{StatusCode: http.StatusTooManyRequests, Request: r,
		Header: http.Header{"Retry-After": []string{"3600"}},
		Body:   io.NopCloser(strings.NewReader(`{"error":{"code":"rate_limit_exceeded"}}`))}, nil
}

func TestProviderRetryAfterWaitsOnlyItsAuthRouteWithoutFallback(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	transport := &modelThrottleTransport{t: t}
	var otherCalls atomic.Int32
	other := backend{func(context.Context, provider.Input) (provider.Turn, error) {
		otherCalls.Add(1)
		return provider.Turn{Text: "independent route"}, nil
	}}
	engine, err := newTestEngine(t, ctx, core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{
			provider.OpenAI: openai.New(&http.Client{Transport: transport}), provider.Anthropic: other,
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	input := request(t)
	first, err := engine.Submit(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, first.ID); final.State != core.Failed || transport.calls.Load() != 1 || otherCalls.Load() != 0 {
		t.Fatalf("429 changed provider or retried early: %+v calls=%d other=%d", final, transport.calls.Load(), otherCalls.Load())
	}
	waitingInput := request(t)
	waitingInput.RequestID = "same-auth-route"
	waiting, err := engine.Submit(ctx, waitingInput)
	if err != nil {
		t.Fatal(err)
	}
	if err := modelWaitEvent(ctx, engine, waiting.ID); err != nil {
		t.Fatal(err)
	}
	view := engine.ModelScheduling(waitingInput.Workspace)
	if len(view.Active) != 0 || len(view.Waiting) != 1 || view.Waiting[0].Reason != "provider_backoff" ||
		view.Waiting[0].RetryAt == nil || time.Until(*view.Waiting[0].RetryAt) < 59*time.Minute {
		t.Fatalf("provider backoff was not shared without occupying a slot: %+v", view)
	}
	otherInput := request(t)
	otherInput.RequestID, otherInput.Provider = "other-route", provider.Anthropic
	independent, err := engine.Submit(ctx, otherInput)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, independent.ID); final.State != core.Completed {
		t.Fatal("another provider inherited the cooldown", final.Error)
	}
	if err := engine.Cancel(waiting.ID); err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, waiting.ID); final.State != core.Cancelled ||
		transport.calls.Load() != 1 || otherCalls.Load() != 1 {
		t.Fatal("cancelled cooldown waiter performed an extra provider call")
	}
}
