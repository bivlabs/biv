package claudecode

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

const (
	noticeText = "There's an issue with the selected model (claude-nonexistent-9). It may not exist or you may not have access to it. Run --model to pick a different model."
	noticeLine = `{"type":"assistant","message":{"diagnostics":null,"id":"c452a9e9-1b80-4b63-89f6-5a5179361885","container":null,"model":"<synthetic>","role":"assistant","stop_details":null,"stop_reason":"stop_sequence","stop_sequence":"","type":"message","usage":{"output_tokens_details":null,"input_tokens":0,"output_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"server_tool_use":{"web_search_requests":0,"web_fetch_requests":0},"service_tier":null,"cache_creation":{"ephemeral_1h_input_tokens":0,"ephemeral_5m_input_tokens":0},"inference_geo":null,"iterations":null,"speed":null,"fallback_credit":null},"content":[{"type":"text","text":"` + noticeText + `"}],"context_management":null},"parent_tool_use_id":null,"session_id":"d28fb362-409f-4ce8-90aa-cc61d9b6d492","uuid":"5f8ed47a-63f6-4426-9cd9-e85995f187c1","timestamp":"2026-11-18T10:58:20.316Z","error":"model_not_found","request_id":"req_011ChAGuodiEjQZs9bKFPSLt","is_api_error_message":true,"api_error_status":404}`
	resultLine = `{"duration_api_ms":0,"stop_reason":"stop_sequence","session_id":"d28fb362-409f-4ce8-90aa-cc61d9b6d492","total_cost_usd":0,"usage":{"output_tokens_details":{"thinking_tokens":0},"input_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":0,"server_tool_use":{"web_search_requests":0,"web_fetch_requests":0},"service_tier":"standard","cache_creation":{"ephemeral_1h_input_tokens":0,"ephemeral_5m_input_tokens":0},"inference_geo":"","iterations":[],"speed":"standard","fallback_credit":null},"modelUsage":{},"permission_denials":[],"terminal_reason":"api_error","fast_mode_state":"off","is_error":true,"num_turns":1,"subtype":"success","api_error_status":404,"result":"` + noticeText + `","type":"result","duration_ms":606,"uuid":"127f5cc9-4c79-458d-bc7b-747b799ddbb7","queued_turn_count":0,"result_index":0}`
	startLines = `{"type":"system","subtype":"init","session_id":"d28fb362-409f-4ce8-90aa-cc61d9b6d492","model":"claude-nonexistent-9"}` + "\n" +
		`{"type":"system","subtype":"status","status":"requesting","session_id":"d28fb362-409f-4ce8-90aa-cc61d9b6d492","uuid":"9f09209e-55f5-4c99-87ae-61bdec81f51c"}`
)

func replay(t *testing.T, lines ...string) (*run, provider.Turn, error, []string) {
	t.Helper()
	r := &run{seen: make(map[string]bool), announced: make(map[string]bool),
		partials: make(map[int]partialBlock), streamed: make(map[string]bool)}
	var shown []string
	emit := func(text string) error { shown = append(shown, text); return nil }
	for _, line := range strings.Split(strings.Join(lines, "\n"), "\n") {
		var event streamEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("fixture line: %v", err)
		}
		if final, turn, err := r.take(event, emit); final {
			return r, turn, err, shown
		}
	}
	t.Fatal("the stream never ended the turn")
	return nil, provider.Turn{}, nil, nil
}

func TestAClaudeCodeErrorNoticeGoesWithTheFailureNotTheReply(t *testing.T) {
	r, turn, err, shown := replay(t, startLines, noticeLine, resultLine)
	if len(shown) != 0 || turn.Text != "" || r.text.Len() != 0 {
		t.Fatalf("the notice became reply text: shown %q, turn %q, kept %q", shown, turn.Text, r.text.String())
	}
	failure := provider.Classify(err)
	if failure.Reason != "model_entitlement" || failure.ProviderCode != "model_not_found" ||
		failure.RequestID != "req_011ChAGuodiEjQZs9bKFPSLt" || failure.Status != 404 || failure.Code != "" {
		t.Fatalf("the notice's failure: %+v", failure)
	}
	var refused *provider.HTTPError
	if !errors.As(err, &refused) || refused.ModelNamed {
		t.Fatalf("the reason came from the text, not the notice's code: %+v", refused)
	}
	body := string(failure.Body)
	for _, want := range []string{`"error":"model_not_found"`, `"request_id":"req_011ChAGuodiEjQZs9bKFPSLt"`, `"notice":"` + noticeText} {
		if !strings.Contains(body, want) {
			t.Fatalf("the diagnostic body lacks %s: %s", want, body)
		}
	}
	unmarked := strings.Replace(resultLine, `"is_error":true`, `"is_error":false`, 1)
	if _, turn, err, shown := replay(t, startLines, noticeLine, unmarked); err != nil || turn.Text != "" || len(shown) != 0 {
		t.Fatalf("an unmarked result after a notice answered %q (shown %q): %v", turn.Text, shown, err)
	}
}

func TestClaudeCodeTextStreamedBeforeAnErrorNoticeStaysAndTheNoticeDoesNot(t *testing.T) {
	streamed := `{"type":"assistant","message":{"id":"msg_1","content":[{"type":"text","text":"Looking at the files."}],` +
		`"usage":{"input_tokens":3,"output_tokens":5}}}`
	r, _, err, shown := replay(t, startLines, streamed, noticeLine, resultLine)
	if !slices.Equal(shown, []string{"Looking at the files."}) || r.text.String() != "Looking at the files." ||
		r.used.Input != 3 || r.used.Output != 5 {
		t.Fatalf("shown %q, kept %q, used %+v", shown, r.text.String(), r.used)
	}
	if failure := provider.Classify(err); failure.Reason != "model_entitlement" || failure.ProviderCode != "model_not_found" {
		t.Fatalf("the failure after real text: %+v", failure)
	}
}

func TestAClaudeCodeReplyWithoutANoticeIsUnchanged(t *testing.T) {
	reply := `{"type":"assistant","message":{"id":"msg_1","content":[{"type":"text","text":"Hello."}]}}`
	done := `{"type":"result","subtype":"success","is_error":false,"result":"Hello."}`
	if _, turn, err, shown := replay(t, startLines, reply, done); err != nil || turn.Text != "Hello." || !slices.Equal(shown, []string{"Hello."}) {
		t.Fatalf("a plain reply became %q (shown %q): %v", turn.Text, shown, err)
	}
	if _, turn, err, _ := replay(t, startLines, done); err != nil || turn.Text != "Hello." {
		t.Fatalf("a result-only reply became %q: %v", turn.Text, err)
	}
}

func TestClaudeCodeResultsMapToFailureReasons(t *testing.T) {
	cases := []struct {
		name   string
		limit  *rateLimit
		event  streamEvent
		reason string
		code   string
	}{
		{"error subtype", nil, streamEvent{Type: "result", Subtype: "error_during_execution", IsError: true,
			Result: "tool bridge failed"}, "route_process_failed", "error_during_execution"},
		{"unnamed subtype", nil, streamEvent{Type: "result", Subtype: "error_new_kind", IsError: true}, "route_process_failed", "error"},
		{"plan limit", &rateLimit{Status: "rejected", ResetsAt: 1900000000}, streamEvent{Type: "result", IsError: true},
			"plan_window_used", "usage_limit_reached"},
		{"overloaded", nil, streamEvent{Type: "result", IsError: true, APIErrorStatus: 529}, "overloaded", ""},
		{"api 401", nil, streamEvent{Type: "result", IsError: true, APIErrorStatus: 401}, "auth_expired", ""},
		{"api 500", nil, streamEvent{Type: "result", IsError: true, APIErrorStatus: 500}, "server_error", ""},
		{"missing model", nil, streamEvent{Type: "result", Subtype: "success", IsError: true, APIErrorStatus: 404,
			Result: "There's an issue with the selected model (claude-nonexistent-9). It may not exist or you may not have access to it."},
			"model_entitlement", ""},
		{"api 404", nil, streamEvent{Type: "result", IsError: true, APIErrorStatus: 404, Result: "Not found"}, "bad_request", ""},
		{"too old for the model", nil, streamEvent{Type: "result", IsError: true, APIErrorStatus: 400,
			Result: "API Error: 400 Claude Code 2.1.219 does not support this model; version 2.1.255 or newer is required. Run 'claude update', or update the Claude desktop app, then try again."},
			"model_entitlement", "claude_code_version_too_old"},
		{"too old for the organization", nil, streamEvent{Type: "result", IsError: true, APIErrorStatus: 400,
			Result: "API Error: 400 Claude Code 2.1.285 or later is required for your organization. You're on 2.1.240. Run 'claude update', or update the Claude desktop app, to continue."},
			"model_entitlement", "claude_code_version_too_old"},
		{"another 400", nil, streamEvent{Type: "result", IsError: true, APIErrorStatus: 400,
			Result: "API Error: 400 This model does not support the requested thinking mode in Claude Code."}, "bad_request", ""},
	}
	for _, test := range cases {
		err := (&run{limit: test.limit}).failure(test.event)
		failure := provider.Classify(err)
		if failure.Reason != test.reason || failure.ProviderCode != test.code || len(failure.Body) == 0 {
			t.Errorf("%s: %+v", test.name, failure)
		}
		if test.reason == "route_process_failed" && !errors.Is(err, ErrRun) {
			t.Errorf("%s: no longer an ErrRun: %v", test.name, err)
		}
	}
	if ErrRun.Error() != "run through Claude Code failed" {
		t.Fatalf("the run error's text changed: %q", ErrRun)
	}
}

func TestAnOlderClaudeCodesRefusalIsKnownByItsCode(t *testing.T) {
	notice := strings.NewReplacer(`"error":"model_not_found"`, `"error":"claude_code_version_too_old"`, noticeText, "Update to continue.",
		`"api_error_status":404`, `"api_error_status":400`)
	_, _, err, _ := replay(t, startLines, notice.Replace(noticeLine), notice.Replace(resultLine))
	if failure := provider.Classify(err); failure.Reason != "model_entitlement" || failure.Code != provider.ClaudeCodeTooOld ||
		failure.ProviderCode != provider.ClaudeCodeTooOld || failure.Status != 400 {
		t.Fatalf("%+v", failure)
	}
}

func TestAClaudeCodeThatCannotStartFailsInTheProcessStartPhase(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "ppcc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	client, err := New(Config{Executable: filepath.Join(dir, "missing-claude"), Directory: dir, Bridge: []string{"bridge"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	_, err = client.Complete(t.Context(), provider.Input{RunID: "run", Model: "fixture",
		Messages: []provider.Message{{Role: provider.User, Content: "hi"}}}, func(string) error { return nil })
	failure := provider.Classify(err)
	if !errors.Is(err, ErrRun) || failure.Reason != "route_process_failed" || failure.Phase != provider.PhaseProcessStart ||
		!strings.Contains(err.Error(), "did not start") {
		t.Fatalf("start failure classified as %+v (%v)", failure, err)
	}
}
