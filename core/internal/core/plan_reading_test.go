package core_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

type planReader struct {
	backend
	read func(context.Context) (*provider.Quota, error)
}

func (b planReader) ReadQuota(ctx context.Context, _ provider.Credential) (*provider.Quota, error) {
	return b.read(ctx)
}

func TestLoopPlanReadings(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	reset := now.Add(time.Hour)
	windows := func(used float64) *provider.Quota {
		return &provider.Quota{Windows: []provider.QuotaWindow{{Name: "primary", UsedPercent: used, ResetAt: reset}}}
	}
	for _, tc := range []struct {
		name  string
		age   time.Duration
		old   float64
		reads int32
		start float64
		other bool
	}{
		{"fresh", quota.FreshFor, 4, 0, 4, false},
		{"stale", time.Minute, 4, 1, 7, true},
		{"equal", time.Minute, 7, 1, 7, false},
		{"lower", time.Minute, 9, 1, 7, false},
		{"reset", time.Minute, 4, 1, 7, false},
		{"other-binding", time.Minute, 4, 1, 7, false},
		{"failure", time.Minute, 4, 1, -1, false},
		{"invalid-start", time.Minute, 4, 1, -1, false},
		{"timeout", time.Minute, 4, 1, -1, false},
		{"silent-final", time.Minute, 4, 1, 7, true},
		{"non-loop", time.Minute, 4, 0, -1, false},
		{"api-key", time.Minute, 4, 0, -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads, calls atomic.Int32
			generating := make(chan struct{})
			model := planReader{backend: backend{func(context.Context, provider.Input) (provider.Turn, error) {
				n := calls.Add(1)
				if n == 1 {
					close(generating)
				}
				q := windows(7 + float64(n))
				if n == 2 && tc.name == "silent-final" {
					q = nil
				}
				return provider.Turn{Text: "All tests pass.", Quota: q}, nil
			}}, read: func(ctx context.Context) (*provider.Quota, error) {
				reads.Add(1)
				switch tc.name {
				case "failure":
					return nil, errors.New("fixture unavailable")
				case "invalid-start":
					return windows(101), nil
				case "timeout":
					<-ctx.Done()
					select {
					case <-generating:
						return windows(99), nil
					case <-t.Context().Done():
						return nil, t.Context().Err()
					}
				}
				return windows(7), nil
			}}
			e, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Clock: func() time.Time { return now },
				Credentials: credentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: model}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := e.Close(); err != nil {
					t.Error(err)
				}
			})
			if tc.name == "timeout" {
				core.ShortenPlanReadForTest(e, 200*time.Millisecond)
			}
			oldReset := reset
			if tc.name == "reset" {
				oldReset = reset.Add(-time.Hour)
			}
			previous := quota.Status{Provider: "openai", Auth: "oauth", ObservedAt: now.Add(-tc.age), Source: "response",
				Windows: []quota.Window{{Name: "primary", UsedPercent: tc.old, ResetAt: &oldReset}}}
			if tc.name == "other-binding" {
				previous.BindingID = "unrelated"
			}
			if err := e.Quota.Record(previous); err != nil {
				t.Fatal(err)
			}
			r := request(t)
			r.Auth, r.Loop.Version = provider.OAuth, 1
			if tc.name == "non-loop" {
				r.Loop.Version = 0
			} else if tc.name == "api-key" {
				r.Auth = provider.APIKey
			}
			run := offerRun(t, e, r)
			if run.State != core.Completed || reads.Load() != tc.reads {
				t.Fatalf("state=%s err=%s reads=%d", run.State, run.Error, reads.Load())
			}
			var start, end *core.PlanReading
			var requested, repaired bool
			for _, ev := range runEvents(t, e, run.ID) {
				if ev.Kind == "model_request" {
					requested = true
				}
				if ev.CompletionVerdict != nil && ev.CompletionVerdict.Repair {
					repaired = true
				}
				if ev.PlanReading == nil {
					continue
				}
				switch {
				case ev.Kind == "message" && !requested && start == nil:
					start = ev.PlanReading
				case ev.CompletionVerdict != nil && !ev.CompletionVerdict.Repair && end == nil:
					end = ev.PlanReading
				default:
					t.Fatalf("unexpected reading on %s at %d", ev.Kind, ev.Sequence)
				}
			}
			if (start != nil) != (tc.start >= 0) {
				t.Fatalf("start=%+v", start)
			}
			if start != nil {
				prior := start.Previous
				wantPrior := tc.reads == 1 && tc.name != "other-binding"
				if (prior != nil) != wantPrior {
					t.Fatalf("previous=%+v, want present=%t", prior, wantPrior)
				}
				if prior != nil && (!prior.ObservedAt.Equal(previous.ObservedAt) || len(prior.Windows) != 1 ||
					prior.Windows[0].Name != "primary" || prior.Windows[0].UsedPercent != tc.old ||
					prior.Windows[0].ResetAt == nil || !prior.Windows[0].ResetAt.Equal(oldReset)) {
					t.Fatalf("wrong previous observation: %+v", prior)
				}
				wantAt := now
				if tc.reads == 0 {
					wantAt = previous.ObservedAt
				}
				if !start.ObservedAt.Equal(wantAt) || start.Provider != "openai" || len(start.Windows) != 1 ||
					start.Windows[0].UsedPercent != tc.start || (start.Elsewhere != nil) != tc.other {
					t.Fatalf("wrong start: %+v", start)
				}
				if a := start.Elsewhere; a != nil && (a.Window != "primary" || a.UsedPercent != 3 || a.AgeMS != tc.age.Milliseconds()) {
					t.Fatalf("unexpected prior activity: %+v", a)
				}
			}
			wantEnd := r.Loop.Version == 1 && r.Auth == provider.OAuth && tc.name != "silent-final"
			if (end != nil) != wantEnd || end != nil && (end.Previous != nil || !repaired || calls.Load() != 2 || len(end.Windows) != 1 ||
				end.Windows[0].UsedPercent != 9 || !end.Windows[0].ResetAt.Equal(reset) || !end.ObservedAt.Equal(now)) {
				t.Fatalf("end=%+v calls=%d repair=%t", end, calls.Load(), repaired)
			}
		})
	}
}
