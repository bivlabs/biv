package core_test

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func TestUsageReportCountsOnlyOwnAttemptsAndPreservesUnknown(t *testing.T) {
	directory := t.TempDir()
	zero, input, output := int64(0), int64(12), int64(3)
	u, err := provider.ParseUsage(provider.OpenAI, &input, &output, &zero, nil)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	config := core.Config{Directory: directory, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(context.Context, provider.Input) (provider.Turn, error) {
			calls++
			if calls == 3 {
				return provider.Turn{}, errors.New("unreported failed attempt")
			}
			return provider.Turn{Text: "done", Usage: u}, nil
		}}}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	inputRequest := request(t)
	first, err := engine.Submit(t.Context(), inputRequest)
	if err != nil {
		t.Fatal(err)
	}
	first = completed(t, engine, first.ID)
	inputRequest.RequestID = "fork-usage"
	inputRequest.Fork = &core.ForkReference{RunID: first.ID, Sequence: first.Sequence}
	second, err := engine.Submit(t.Context(), inputRequest)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, second.ID)
	inputRequest.RequestID, inputRequest.Fork = "failure-usage", nil
	third, err := engine.Submit(t.Context(), inputRequest)
	if err != nil {
		t.Fatal(err)
	}
	if completed(t, engine, third.ID).State != core.Failed {
		t.Fatal("failure fixture unexpectedly succeeded")
	}
	report, err := engine.Usage(t.Context(), core.UsageSpanQuery{Workspace: inputRequest.Workspace, Now: time.Now()})
	if err != nil || len(report.Sources) != 3 || len(report.Groups) != 2 {
		t.Fatalf("report: %+v %v", report, err)
	}
	for _, g := range report.Groups {
		switch g.Purpose {
		case "generation":
			if g.Attempts != 2 || g.Succeeded != 2 || g.UsageEvents != 2 ||
				g.Tokens["total_input"].Value == nil || *g.Tokens["total_input"].Value != 24 ||
				g.Tokens["cache_read"].Value == nil || *g.Tokens["cache_read"].Value != 0 ||
				g.Tokens["cache_write"].Value != nil || g.Tokens["cache_write"].Unreported != 2 {
				t.Fatalf("fork double-counted context or lost unknown/zero: %+v", g)
			}
		case "failed_attempt":
			if g.Attempts != 1 || g.Failed != 1 || g.UsageEvents != 0 ||
				g.Tokens["total_input"].Value != nil || g.Tokens["total_input"].Unreported != 1 {
				t.Fatalf("failed attempt lost unknown usage: %+v", g)
			}
		default:
			t.Fatalf("unexpected group: %+v", g)
		}
	}
	empty, err := engine.Usage(t.Context(), core.UsageSpanQuery{Workspace: t.TempDir(), Now: time.Now()})
	if err != nil || len(empty.Sources) != 0 || len(empty.Groups) != 0 {
		t.Fatalf("workspace filter: %+v %v", empty, err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := engine.Usage(t.Context(), core.UsageSpanQuery{Workspace: inputRequest.Workspace, Now: time.Now()})
	if err != nil || !reflect.DeepEqual(report.Groups, replay.Groups) || !reflect.DeepEqual(report.Sources, replay.Sources) {
		t.Fatalf("usage replay changed: %+v %v", replay, err)
	}
}

func TestUsageReportRejectsOverflow(t *testing.T) {
	n := int64(math.MaxInt64)
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(context.Context, provider.Input) (provider.Turn, error) {
			return provider.Turn{Text: "done", Usage: provider.Usage{Known: true,
				Normalized: &provider.TokenUsage{OutputTokens: &n}}}, nil
		}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	spec := request(t)
	for _, id := range []string{"large-1", "large-2"} {
		spec.RequestID = id
		run, err := engine.Submit(t.Context(), spec)
		if err != nil {
			t.Fatal(err)
		}
		completed(t, engine, run.ID)
	}
	if _, err := engine.Usage(t.Context(), core.UsageSpanQuery{Now: time.Now()}); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("overflow became a total: %v", err)
	}
}

func TestUsageSpansCountOnlyTheAskedWorkspace(t *testing.T) {
	zero, input, output := int64(0), int64(12), int64(3)
	u, err := provider.ParseUsage(provider.OpenAI, &input, &output, &zero, nil)
	if err != nil {
		t.Fatal(err)
	}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(context.Context, provider.Input) (provider.Turn, error) {
			return provider.Turn{Text: "done", Usage: u}, nil
		}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	mine, other := request(t), request(t)
	other.RequestID = "other-workspace"
	var runs []core.Run
	for _, spec := range []core.Request{mine, other} {
		run, err := engine.Submit(t.Context(), spec)
		if err != nil {
			t.Fatal(err)
		}
		runs = append(runs, completed(t, engine, run.ID))
	}
	if _, err := engine.ChangeSessionLabel(t.Context(), core.SessionLabelChange{Workspace: mine.Workspace,
		SessionID: runs[0].SessionID, RequestID: "usage-label", Label: "Usage fixture"}); err != nil {
		t.Fatal(err)
	}
	spans, err := core.UsageSpans(t.Context(), engine, core.UsageSpanQuery{Workspace: mine.Workspace, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	in, write := spans.Total.Tokens.TotalInput, spans.Total.Tokens.CacheWrite
	if spans.Billing != "unmeasured" || len(spans.Days) != 14 || in.Value == nil || *in.Value != 12 || in.Reported != 1 ||
		write.Value != nil || write.Unreported != 1 || spans.Total.Turns != 0 || len(spans.Conversations) != 1 {
		t.Fatalf("another workspace was counted or a counter was invented: %+v", spans)
	}
	if c := spans.Conversations[0]; c.Thread != protocol.ThreadID(runs[0].SessionID) || c.Workspace != mine.Workspace || c.Title != "Usage fixture" {
		t.Fatalf("conversation: %+v", c)
	}
	all, err := core.UsageSpans(t.Context(), engine, core.UsageSpanQuery{Now: time.Now()})
	if err != nil || *all.Total.Tokens.TotalInput.Value != 24 || len(all.Conversations) != 2 {
		t.Fatalf("all workspaces: %+v %v", all, err)
	}
	for _, q := range []core.UsageSpanQuery{{Days: 36}, {Days: -1}, {Workspace: "relative"}} {
		q.Now = time.Now()
		if _, err := core.UsageSpans(t.Context(), engine, q); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("%+v: %v", q, err)
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := core.UsageSpans(cancelled, engine, core.UsageSpanQuery{Now: time.Now()}); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled read kept scanning: %v", err)
	}
}
