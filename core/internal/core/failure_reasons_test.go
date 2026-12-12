package core_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

const echoedPrompt = "Summarize the quarterly ledger for the finance review without changing totals."

type boundCredentials struct{}

func (boundCredentials) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture", BindingID: "binding-digest"}, nil
}

func failureEngine(t *testing.T, adapter provider.Backend) *core.Engine {
	t.Helper()
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: boundCredentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}, RetryBaseDelay: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	return engine
}

func recordedFailures(t *testing.T, engine *core.Engine, id core.RunID) ([]core.RecoveryDecision, []core.ModelMetrics) {
	t.Helper()
	_, events, _, err := engine.Snapshot(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	var decisions []core.RecoveryDecision
	var metrics []core.ModelMetrics
	for _, event := range events {
		if event.Recovery != nil {
			decisions = append(decisions, *event.Recovery)
		}
		if event.ModelMetrics != nil {
			metrics = append(metrics, *event.ModelMetrics)
		}
	}
	return decisions, metrics
}

type showingBackend struct {
	backend
	show func(context.Context, provider.Input, func(string) error) (provider.Turn, error)
}

func (b showingBackend) Complete(ctx context.Context, in provider.Input, emit func(string) error) (provider.Turn, error) {
	return b.show(ctx, in, emit)
}

func TestTextShownBeforeAFailureNeverReachesLaterModelInput(t *testing.T) {
	const notice = "There's an issue with the selected model (claude-nonexistent-9). It may not exist or you may not have access to it."
	var calls atomic.Int32
	later := make(chan []provider.Message, 1)
	engine := failureEngine(t, showingBackend{show: func(_ context.Context, in provider.Input, emit func(string) error) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			if err := emit(notice); err != nil {
				return provider.Turn{}, err
			}
			return provider.Turn{}, refusal(404, "model_not_found")
		}
		later <- slices.Clone(in.Messages)
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	failed, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, failed.ID); final.State != core.Failed {
		t.Fatalf("the refused turn did not fail the run: %+v", final)
	}
	_, events, _, err := engine.Snapshot(failed.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	shown := false
	for _, event := range events {
		shown = shown || event.Kind == "text_delta" && event.Text == notice
		if event.Message != nil && event.Message.Role == provider.Assistant {
			t.Fatalf("the failed turn wrote an assistant message: %+v", event.Message)
		}
	}
	if !shown {
		t.Fatal("the shown text was not journaled, so this test proves nothing")
	}
	next := input
	next.RequestID, next.Prompt, next.SessionID = "after-failure", "again", failed.SessionID
	run, err := engine.Submit(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("the follow-up run: %+v", final)
	}
	messages := <-later
	if !slices.ContainsFunc(messages, func(m provider.Message) bool { return m.Role == provider.User && m.Content == input.Prompt }) {
		t.Fatalf("the failed run's history was not replayed, so this test proves nothing: %+v", messages)
	}
	for _, message := range messages {
		if message.Role == provider.Assistant || strings.Contains(message.Content, notice) {
			t.Fatalf("the failed turn's shown text reached model input: %+v", message)
		}
	}
}

func refusal(status int, code string, header ...string) *provider.HTTPError {
	response := &http.Response{StatusCode: status, Header: http.Header{}}
	for i := 0; i+1 < len(header); i += 2 {
		response.Header.Set(header[i], header[i+1])
	}
	return provider.HTTPFailure(response, code)
}

func TestRecoveryRecordsCarryReasonActionRouteAndProviderDetails(t *testing.T) {
	var calls atomic.Int32
	engine := failureEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			return provider.Turn{}, refusal(429, "rate_limit_exceeded", "Retry-After", "0", "X-Request-Id", "req_fixture_1")
		}
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	input.Auth, input.MaxRetries = provider.OAuth, 1
	if err := engine.Quota.Record(quota.Status{Provider: "openai", Auth: "oauth", ObservedAt: time.Now().UTC(),
		Source: "query", Windows: []quota.Window{{Name: "five_hour", UsedPercent: 85}}}); err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("a short rate limit was not recovered: %+v", final)
	}
	decisions, metrics := recordedFailures(t, engine, run.ID)
	if len(decisions) != 1 {
		t.Fatalf("recovery decisions: %+v", decisions)
	}
	d := decisions[0]
	if d.Category != "rate_limit" || d.Action != "retry" || d.FailureReason != "rate_limit_short" ||
		d.FailureAction != "wait_retry" || d.Outcome != "" || d.Status != 429 || d.Turn != 1 || d.Attempt != 1 {
		t.Fatalf("decision words: %+v", d)
	}
	if d.Route == nil || d.Route.Provider != provider.OpenAI || d.Route.Auth != provider.OAuth || d.Route.Model != "fixture" ||
		d.Route.Account != "binding-digest" || d.Phase != provider.PhaseBeforeFirstByte ||
		d.ProviderCode != "rate_limit_exceeded" || d.RequestID != "req_fixture_1" ||
		d.QuotaUsedPct == nil || *d.QuotaUsedPct != 85 || d.ElapsedMS < 0 || d.BytesBeforeFail != 0 || d.DiagnosticRef != "" {
		t.Fatalf("decision details: %+v route=%+v", d, d.Route)
	}
	last := metrics[len(metrics)-1]
	if !last.Succeeded || last.Recovered == nil || *last.Recovered != (core.RecoveredFrom{FailureReason: "rate_limit_short",
		FailureAction: "wait_retry", Outcome: "recovered", Failures: 1}) {
		t.Fatalf("the success did not settle the failure: %+v", last)
	}
}

func TestStoppedAndExhaustedFailuresReachTheRunFailure(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		err     error
		retries int
		reason  string
		action  string
		outcome string
		phase   string
		calls   int32
	}{
		{"exhausted server error", "", refusal(500, "api_error"), 1, "server_error", "wait_retry", "exhausted", provider.PhaseBeforeFirstByte, 2},
		{"partial output", "partial", refusal(529, ""), 3, "overloaded", "stop_owner", "stopped", provider.PhaseMidStream, 1},
		{"spend cap", "", refusal(429, "insufficient_quota"), 3, "spend_cap", "stop_owner", "stopped", provider.PhaseBeforeFirstByte, 1},
		{"api key 401", "", refusal(401, ""), 3, "auth_revoked", "stop_owner", "stopped", provider.PhaseBeforeFirstByte, 1},
		{"long retry-after", "", refusal(429, "", "Retry-After", "120"), 3, "rate_limit_unknown", "wait_retry", "exhausted", provider.PhaseBeforeFirstByte, 1},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			engine := failureEngine(t, streamingBackend{backend{func(context.Context, provider.Input) (provider.Turn, error) {
				calls.Add(1)
				return provider.Turn{Text: test.text}, test.err
			}}})
			input := request(t)
			input.MaxRetries = test.retries
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			if final.State != core.Failed || calls.Load() != test.calls || final.Failure == nil {
				t.Fatalf("run %+v after %d calls", final, calls.Load())
			}
			f := final.Failure
			if f.FailureReason != test.reason || f.FailureAction != test.action || f.Outcome != test.outcome || f.Action != "stop" {
				t.Fatalf("run failure words: %+v", f)
			}
			decisions, _ := recordedFailures(t, engine, run.ID)
			last := decisions[len(decisions)-1]
			if last.FailureReason != test.reason || last.Outcome != test.outcome || last.Phase != test.phase ||
				int64(len(test.text)) != last.BytesBeforeFail || last.Attempt != int(test.calls) {
				t.Fatalf("last decision: %+v", last)
			}
		})
	}
}

func TestAnUnexplainedFailureKeepsOnlyAMaskedBodyForTheOwner(t *testing.T) {
	secret := "sk-" + "ant-api03-OwnerOnlySecretValue123"
	body := `{"error":{"message":"refused: ` + echoedPrompt + `","authorization":"Bearer ` + secret + `"}}`
	engine := failureEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		failure := refusal(429, "")
		failure.Body = []byte(body)
		return provider.Turn{}, failure
	}})
	input := request(t)
	input.Prompt = echoedPrompt
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, run.ID)
	decisions, _ := recordedFailures(t, engine, run.ID)
	if final.State != core.Failed || len(decisions) != 1 || decisions[0].FailureReason != "rate_limit_unknown" ||
		decisions[0].DiagnosticRef == "" {
		t.Fatalf("no diagnostic record: %+v %+v", final.Failure, decisions)
	}
	record, err := engine.Diagnostics.Get(decisions[0].DiagnosticRef)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(record.Body, secret) || strings.Contains(record.Body, "quarterly ledger") ||
		record.RunID != string(run.ID) || record.Reason != "rate_limit_unknown" || record.HTTPStatus != 429 {
		t.Fatalf("diagnostic record: %+v", record)
	}
	_, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		data, err := event.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), secret) || strings.Contains(string(data), "refused:") {
			t.Fatalf("the body reached a run event: %s", data)
		}
	}
	if strings.Contains(final.Error, "refused:") || strings.Contains(final.Error, secret) {
		t.Fatalf("the body reached the run error: %s", final.Error)
	}
}

func TestTheFailureSummaryReadsADayFromTheJournals(t *testing.T) {
	var serverFailed atomic.Bool
	engine := failureEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		switch prompt := in.Messages[len(in.Messages)-1].Content; {
		case strings.HasPrefix(prompt, "limited"):
			return provider.Turn{}, refusal(429, "mystery_limit_code")
		case prompt == "server" && serverFailed.CompareAndSwap(false, true):
			return provider.Turn{}, refusal(500, "api_error")
		case prompt == "broken":
			return provider.Turn{}, errors.New("transport outcome unknown")
		}
		return provider.Turn{Text: "done"}, nil
	}})
	if err := engine.Quota.Record(quota.Status{Provider: "openai", Auth: "oauth", ObservedAt: time.Now().UTC(),
		Source: "query", Windows: []quota.Window{{Name: "five_hour", UsedPercent: 85}}}); err != nil {
		t.Fatal(err)
	}
	var runs []core.RunID
	for _, prompt := range []string{"limited-1", "limited-2", "limited-3", "server", "broken"} {
		input := request(t)
		input.RequestID, input.Prompt, input.Auth, input.MaxRetries = prompt, prompt, provider.OAuth, 1
		run, err := engine.Submit(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		completed(t, engine, run.ID)
		runs = append(runs, run.ID)
	}
	var first, last time.Time
	for _, id := range runs {
		_, events, _, err := engine.Snapshot(id, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if event.Recovery != nil {
				if first.IsZero() {
					first = event.Time
				}
				last = event.Time
			}
		}
	}
	day := first.In(time.Local).Format(time.DateOnly)
	if last.In(time.Local).Format(time.DateOnly) != day {
		t.Skip("the fixture runs straddled local midnight")
	}
	summary, err := engine.FailureSummary(day)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Failures != 5 || summary.Unknown != 1 || summary.UnknownRatio != 0.2 {
		t.Fatalf("counts: %+v", summary)
	}
	actions := map[string]core.ActionOutcomes{}
	for _, action := range summary.ByAction {
		actions[action.Action] = action
	}
	if a := actions["stop_owner"]; a.Total != 4 || a.Stopped != 4 || a.Recovered != 0 {
		t.Fatalf("stop_owner: %+v", a)
	}
	if a := actions["wait_retry"]; a.Total != 1 || a.Recovered != 1 || a.RecoveredRate != 1 || a.ExhaustedRate != 0 {
		t.Fatalf("wait_retry: %+v", a)
	}
	routes := map[string]int{}
	for _, entry := range summary.ByReasonRoute {
		if entry.Provider != provider.OpenAI || entry.Auth != provider.OAuth || entry.Account != "binding-digest" {
			t.Fatalf("route: %+v", entry)
		}
		routes[entry.Reason] = entry.Count
	}
	if routes["rate_limit_unknown"] != 3 || routes["server_error"] != 1 || routes["unknown"] != 1 {
		t.Fatalf("reason x route: %+v", summary.ByReasonRoute)
	}
	failed := map[string]int{}
	for _, entry := range summary.FailedRuns {
		failed[entry.Reason+"/"+entry.Category] = entry.Count
	}
	if len(failed) != 2 || failed["rate_limit_unknown/rate_limit"] != 3 || failed["unknown/unknown"] != 1 {
		t.Fatalf("failed runs: %+v", summary.FailedRuns)
	}
	if len(summary.Bursts) != 1 || summary.Bursts[0].Reason != "rate_limit_unknown" || summary.Bursts[0].Count != 3 {
		t.Fatalf("bursts: %+v", summary.Bursts)
	}
	if len(summary.NewProviderCodes) != 2 || !strings.HasPrefix(summary.NewProviderCodes[1], "sha256:") ||
		summary.NewProviderCodes[0] != "api_error" {
		t.Fatalf("new provider codes: %+v", summary.NewProviderCodes)
	}
	if len(summary.PlanLines) != 5 {
		t.Fatalf("plan lines: %+v", summary.PlanLines)
	}
	for _, line := range summary.PlanLines {
		if line.Line != "switch" || line.SwitchAt != 20 || line.StopAt != 3 || line.UsedPercent == nil || *line.UsedPercent != 85 {
			t.Fatalf("plan line: %+v", line)
		}
	}
	other, err := engine.FailureSummary(first.In(time.Local).AddDate(0, 0, -1).Format(time.DateOnly))
	if err != nil || other.Failures != 0 || len(other.NewProviderCodes) != 0 || len(other.FailedRuns) != 0 {
		t.Fatalf("the day before saw today's failures: %+v %v", other, err)
	}
	if _, err := engine.FailureSummary("2026-13-40"); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("an invalid day was accepted: %v", err)
	}
}
