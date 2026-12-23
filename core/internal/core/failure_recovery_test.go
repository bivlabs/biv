package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/anthropic"
)

type recoveryTransport func(*http.Request) (*http.Response, error)

func (f recoveryTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func anthropicEngine(t *testing.T, handler func(w http.ResponseWriter, body string)) *core.Engine {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		handler(w, string(body))
	}))
	t.Cleanup(server.Close)
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := server.Client().Transport
	client := anthropic.New(&http.Client{Timeout: 5 * time.Second, Transport: recoveryTransport(func(r *http.Request) (*http.Response, error) {
		if response, ok := noModelRecord(r); ok {
			return response, nil
		}
		local := r.Clone(r.Context())
		local.URL.Scheme, local.URL.Host = target.Scheme, target.Host
		return transport.RoundTrip(local)
	})})
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{}, RetryBaseDelay: time.Millisecond,
		Backends: map[provider.Name]provider.Backend{provider.Anthropic: client}})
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

func sse(w http.ResponseWriter, records ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, record := range records {
		fmt.Fprintf(w, "data: %s\n\n", record)
	}
}

const (
	sseStart = `{"type":"message_start","message":{"usage":{"input_tokens":5,"output_tokens":1}}}`
	sseEnd   = `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`
	sseStop  = `{"type":"message_stop"}`
)

func sseText(index int, text string) []string {
	return []string{fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":{"type":"text","text":""}}`, index),
		fmt.Sprintf(`{"type":"content_block_delta","index":%d,"delta":{"type":"text_delta","text":%q}}`, index, text),
		fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, index)}
}

func anthropicRequest(t *testing.T) core.Request {
	t.Helper()
	input := request(t)
	input.Provider, input.Model = provider.Anthropic, "claude-fixture"
	return input
}

func recoveries(t *testing.T, engine *core.Engine, id core.RunID) ([]core.RecoveryDecision, []core.Event) {
	t.Helper()
	_, events, _, err := engine.Snapshot(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	var decisions []core.RecoveryDecision
	for _, event := range events {
		if event.Recovery != nil {
			decisions = append(decisions, *event.Recovery)
		}
	}
	return decisions, events
}

func recoveredFrom(events []core.Event) *core.RecoveredFrom {
	for _, event := range events {
		if event.ModelMetrics != nil && event.ModelMetrics.Recovered != nil {
			return event.ModelMetrics.Recovered
		}
	}
	return nil
}

func TestAnInvalidAnthropicStreamIsResentWithinTheRetryAllowance(t *testing.T) {
	var calls atomic.Int32
	engine := anthropicEngine(t, func(w http.ResponseWriter, _ string) {
		if calls.Add(1) == 1 {
			sse(w, sseStart, `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"orphan"}}`)
			return
		}
		sse(w, append(append([]string{sseStart}, sseText(0, "done")...), sseEnd, sseStop)...)
	})
	input := anthropicRequest(t)
	input.MaxRetries = 1
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, run.ID)
	decisions, events := recoveries(t, engine, run.ID)
	if final.State != core.Completed || calls.Load() != 2 || len(decisions) != 1 || decisions[0].Action != "retry" ||
		decisions[0].FailureReason != "stream_cut" || decisions[0].Category != "incomplete_stream" {
		t.Fatalf("run ended %v (%s) after %d calls with %+v", final.State, final.Error, calls.Load(), decisions)
	}
	if recovered := recoveredFrom(events); recovered == nil || recovered.FailureReason != "stream_cut" || recovered.Failures != 1 {
		t.Fatalf("the retried call did not settle the failure: %+v", recovered)
	}
}

func TestARefusedThinkingBlockInTheHistoryIsDroppedAndTheTurnResent(t *testing.T) {
	var calls atomic.Int32
	thinking := []string{`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"fixture-signature"}}`,
		`{"type":"content_block_stop","index":0}`}
	engine := anthropicEngine(t, func(w http.ResponseWriter, body string) {
		calls.Add(1)
		if strings.Contains(body, `"type":"thinking"`) {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0.thinking: unexpected value fixture-secret"}}`)
			return
		}
		records := append(append([]string{sseStart}, thinking...), sseText(1, "answer")...)
		sse(w, append(records, sseEnd, sseStop)...)
	})
	input := anthropicRequest(t)
	input.Prompt = "one"
	first, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, first.ID); final.State != core.Completed {
		t.Fatalf("first run failed: %s", final.Error)
	}
	input.RequestID, input.SessionID, input.Prompt = "two", first.SessionID, "two"
	second, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, second.ID)
	decisions, events := recoveries(t, engine, second.ID)
	dropped := false
	for _, event := range events {
		dropped = dropped || event.Kind == "context_provider_state_dropped"
	}
	if final.State != core.Completed || calls.Load() != 3 || len(decisions) != 1 || decisions[0].Action != "drop_provider_state" ||
		decisions[0].FailureReason != "provider_state_rejected" || !dropped || strings.Contains(final.Error, "fixture-secret") {
		t.Fatalf("run ended %v (%s) after %d calls with %+v, dropped %v", final.State, final.Error, calls.Load(), decisions, dropped)
	}
}

func TestNativeCompactionOverTheBudgetGetsOneStrongerSummary(t *testing.T) {
	for _, test := range []struct {
		name  string
		after int64
	}{
		{"fits", 50},
		{"still too large", 19900},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := request(t)
			input.ContextWindowTokens, input.ContextMarginTokens, input.CompactionMaxTokens = 20000, 10, 1000
			if err := os.WriteFile(filepath.Join(input.Workspace, "note"), []byte("new-tool-result"), 0600); err != nil {
				t.Fatal(err)
			}
			overflow := core.OverflowSummaryHeader + "short"
			var modelCalls, summaryCalls, compactCalls atomic.Int32
			adapter := countingBackend{
				kind: provider.ProviderCount,
				compactBackend: compactBackend{
					backend: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
						if in.Tools == nil && strings.HasPrefix(in.Messages[0].Content, "Conversation part 1 of 1") {
							summaryCalls.Add(1)
							return provider.Turn{Text: "short"}, nil
						}
						if modelCalls.Add(1) == 1 {
							return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "c", Name: "read_file", Arguments: []byte(`{"path":"note"}`)}}}, nil
						}
						if in.Messages[0].Content != overflow || in.Messages[len(in.Messages)-1].Content != "new-tool-result" {
							return provider.Turn{}, errors.New("the summary did not replace the history before the tool tail")
						}
						return provider.Turn{Text: "done"}, nil
					}},
					compact: func(context.Context, provider.Input) (provider.Compacted, error) {
						compactCalls.Add(1)
						return provider.Compacted{Messages: []provider.Message{{Role: provider.User, Content: "summary"}}}, nil
					},
				},
				count: func(_ context.Context, in provider.Input) (provider.TokenCount, error) {
					tokens := int64(20000)
					switch {
					case len(in.Messages) == 1:
						tokens = 20
					case in.Messages[0].Content == "summary":
						tokens = 19900
					case in.Messages[0].Content == overflow:
						tokens = test.after
					}
					return provider.TokenCount{InputTokens: tokens, Kind: provider.ProviderCount, Source: "fixture"}, nil
				},
			}
			engine := budgetEngine(t, adapter)
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			decisions, events := recoveries(t, engine, run.ID)
			if summaryCalls.Load() != 1 || compactCalls.Load() != 1 || len(decisions) != 1 ||
				decisions[0].FailureReason != "context_overflow" || decisions[0].FailureAction != "compact" ||
				decisions[0].Category != "context_overflow" || decisions[0].Route == nil {
				t.Fatalf("summaries=%d compactions=%d recoveries=%+v", summaryCalls.Load(), compactCalls.Load(), decisions)
			}
			if test.after < 19890 {
				reason := ""
				for _, event := range events {
					if event.Kind == "context_compacted" && event.Checkpoint != nil {
						reason = event.Checkpoint.Reason
					}
				}
				recovered := recoveredFrom(events)
				if final.State != core.Completed || modelCalls.Load() != 2 || decisions[0].Action != "compact" ||
					decisions[0].Outcome != "" || reason != "overflow_summary" || recovered == nil || recovered.FailureReason != "context_overflow" {
					t.Fatalf("run ended %v (%s) with %+v, checkpoint %q, recovered %+v", final.State, final.Error, decisions, reason, recovered)
				}
				return
			}
			if final.State != core.Failed || modelCalls.Load() != 1 || decisions[0].Action != "stop" || decisions[0].Outcome != "exhausted" ||
				final.Failure == nil || final.Failure.Category != "context_limit" ||
				!strings.Contains(final.Error, "the overflow summary still exceeds the token budget") {
				t.Fatalf("the pass was not bounded: %v (%s) %+v %+v", final.State, final.Error, final.Failure, decisions)
			}
		})
	}
}

func TestAModelTheAccountLacksStopsWithAClearMessage(t *testing.T) {
	const lacks, old = `model "fixture" is not available on this account; pick another with /model`,
		`the installed Claude Code is too old to run model "fixture"; update it to the latest version and try again`
	for _, test := range []struct {
		name    string
		failure *provider.HTTPError
		reason  string
		message string
	}{
		{"anthropic", &provider.HTTPError{Status: 404, ProviderCode: "not_found_error"}, "model_entitlement", lacks},
		{"openai chatgpt account", &provider.HTTPError{Status: 400, ProviderCode: "model_not_found", ModelNamed: true}, "model_entitlement", lacks},
		{"older claude code", &provider.HTTPError{Status: 400, Code: provider.ClaudeCodeTooOld, ProviderCode: provider.ClaudeCodeTooOld}, "model_entitlement", old},
		{"plain 400", &provider.HTTPError{Status: 400, ProviderCode: "invalid_request_error", ModelNamed: true}, "bad_request", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
				calls.Add(1)
				return provider.Turn{}, test.failure
			}})
			input := request(t)
			input.MaxRetries = 2
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			if final.State != core.Failed || calls.Load() != 1 || final.Failure == nil || final.Failure.FailureReason != test.reason ||
				final.Failure.Status != test.failure.Status || final.Failure.FailureAction != "stop_owner" ||
				strings.Contains(final.Error, lacks) != (test.message == lacks) || strings.Contains(final.Error, old) != (test.message == old) ||
				final.Failure.Reason != test.failure.Code ||
				!strings.Contains(final.Error, fmt.Sprintf("provider HTTP status %d", test.failure.Status)) {
				encoded, _ := json.Marshal(final.Failure)
				t.Fatalf("run ended %v after %d calls: %q %s", final.State, calls.Load(), final.Error, encoded)
			}
		})
	}
}
