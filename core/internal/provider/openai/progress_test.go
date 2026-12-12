package openai_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/openai"
)

func TestLateNameDecidesArgumentPrivacyWithoutWeakeningFinalization(t *testing.T) {
	const real = "read"
	const private = "pp_work_disposition_v1"
	for _, tc := range []struct {
		name, tool, args   string
		offered, collision bool
		fail               error
	}{
		{"unoffered", private, workArgs, false, false, nil},
		{"collision", private, `{"value":1}`, true, true, nil},
		{"real late name", real, `{"value":1}`, true, false, nil},
		{"bad real arguments", real, `{`, true, false, nil},
		{"bad private arguments", private, `{`, true, false, nil},
		{"duplicate call id", private, workArgs, true, false, openai.ErrProtocol},
		{"invalid usage", private, workArgs, true, false, openai.ErrProtocol},
		{"incomplete", private, workArgs, true, false, provider.ErrIncompleteStream},
		{"callback", private, workArgs, true, false, errors.New("public callback failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := input(provider.APIKey)
			in.WorkDisposition = tc.offered
			if tc.collision {
				in.Tools = []provider.Tool{{Name: private, Description: "legitimate", Parameters: json.RawMessage(`{"type":"object"}`)}}
			}
			calls := 0
			client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				var body struct {
					Tools []struct{ Name, Description string }
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if tc.collision && (len(body.Tools) != 1 || body.Tools[0].Description != "legitimate") || !tc.offered && len(body.Tools) != 0 {
					t.Error("private schema stole an ordinary name or was not negotiated")
				}
				quoted, _ := json.Marshal(tc.args)
				item := strings.Replace(workCall("a", tc.args), private, tc.tool, 1)
				finish := workComplete(item)
				switch tc.name {
				case "duplicate call id":
					finish = workComplete(item, `{"type":"function_call","id":"other","call_id":"a","name":"read","arguments":"{}"}`)
				case "invalid usage":
					finish = strings.Replace(finish, `"output":`, `"usage":{"input_tokens":-1,"output_tokens":0},"output":`, 1)
				case "incomplete":
					finish = `{"type":"response.incomplete"}`
				}
				sendEvents(t, w, `{"type":"response.output_item.added","output_index":0,"item":{"id":"item-a","type":"function_call","call_id":"a"}}`,
					fmt.Sprintf(`{"type":"response.function_call_arguments.delta","output_index":0,"delta":%s}`, quoted),
					fmt.Sprintf(`{"type":"response.function_call_arguments.done","output_index":0,"arguments":%s}`, quoted),
					`{"type":"response.output_item.done","output_index":0,"item":`+item+`}`, finish)
			})
			var progress []provider.Progress
			var shown []string
			ctx := provider.WithProgress(t.Context(), func(p provider.Progress) error { progress = append(progress, p); return nil })
			turn, err := client.Complete(ctx, in, func(s string) error {
				shown = append(shown, s)
				if tc.name == "callback" {
					return tc.fail
				}
				return nil
			})
			if !errors.Is(err, tc.fail) || calls != 1 || turn.Text != "" || turn.WorkDisposition != nil || tc.name != "callback" && len(shown) != 0 {
				t.Fatalf("unexpected turn %+v emitted=%q requests=%d err=%v", turn, shown, calls, err)
			}
			if tc.fail == nil && (tc.tool == real || tc.collision) {
				want := []provider.Progress{{Kind: provider.ProgressToolCall, CallID: "a", Name: tc.tool}, {Kind: provider.ProgressToolCall, CallID: "a", Text: tc.args}, {Kind: provider.ProgressToolCallDone, CallID: "a"}}
				wantCall := provider.ToolCall{ID: "a", Name: tc.tool, Arguments: []byte(tc.args)}
				if tc.name == "bad real arguments" {
					wantCall.Arguments, wantCall.MalformedArguments = []byte(`{}`), &tc.args
				}
				if !reflect.DeepEqual(progress, want) || !reflect.DeepEqual(turn.ToolCalls, []provider.ToolCall{wantCall}) {
					t.Fatalf("real progress or arguments lost: %+v %+v", progress, turn.ToolCalls)
				}
			} else if tc.name != "duplicate call id" && (len(progress) != 0 || len(turn.ToolCalls) != 0 || turn.Native != nil) {
				t.Fatalf("withheld item escaped: %+v", progress)
			}
		})
	}
}

func TestStreamReportsReasoningSummariesAndToolCalls(t *testing.T) {
	var summaries []string
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Reasoning *struct {
				Summary string `json:"summary"`
			} `json:"reasoning"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Reasoning == nil {
			t.Errorf("request reasoning %+v %v", body.Reasoning, err)
			return
		}
		summaries = append(summaries, body.Reasoning.Summary)
		sendEvents(t, w,
			`{"type":"response.output_item.added","output_index":0,"item":{"id":"rs","type":"reasoning"}}`,
			`{"type":"response.reasoning_summary_part.added","output_index":0,"item_id":"rs","summary_index":0}`,
			`{"type":"response.reasoning_summary_text.delta","output_index":0,"item_id":"rs","summary_index":0,"delta":"Plan"}`,
			`{"type":"response.reasoning_summary_part.added","output_index":0,"item_id":"rs","summary_index":1}`,
			`{"type":"response.reasoning_summary_text.delta","output_index":0,"item_id":"rs","summary_index":1,"delta":"Check"}`,
			`{"type":"response.output_item.added","output_index":1,"item":{"id":"fc","type":"function_call","call_id":"c1","name":"write_file","arguments":""}}`,
			`{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"fc","delta":"{\"path\":"}`,
			`{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"fc","delta":"\"a\"}"}`,
			`{"type":"response.function_call_arguments.done","output_index":1,"item_id":"fc","arguments":"{\"path\":\"a\"}"}`,
			`{"type":"response.completed","response":{"status":"completed","output":[{"id":"rs","type":"reasoning"},{"id":"fc","type":"function_call","status":"completed","call_id":"c1","name":"write_file","arguments":"{\"path\":\"a\"}"}]}}`,
		)
	})
	for _, mode := range []provider.AuthMode{provider.OAuth, provider.APIKey} {
		in := input(mode)
		in.Reasoning = provider.Reasoning{Effort: "medium"}
		var got []provider.Progress
		ctx := provider.WithProgress(t.Context(), func(p provider.Progress) error {
			got = append(got, p)
			return nil
		})
		turn, err := client.Complete(ctx, in, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := []provider.Progress{
			{Kind: provider.ProgressThinking, Text: "Plan"},
			{Kind: provider.ProgressThinking, Text: "\n\n"},
			{Kind: provider.ProgressThinking, Text: "Check"},
			{Kind: provider.ProgressToolCall, CallID: "c1", Name: "write_file"},
			{Kind: provider.ProgressToolCall, CallID: "c1", Text: `{"path":`},
			{Kind: provider.ProgressToolCall, CallID: "c1", Text: `"a"}`},
			{Kind: provider.ProgressToolCallDone, CallID: "c1"},
		}
		if !reflect.DeepEqual(got, want) || len(turn.ToolCalls) != 1 {
			t.Fatalf("%s progress %+v calls %+v", mode, got, turn.ToolCalls)
		}
	}
	if !reflect.DeepEqual(summaries, []string{"auto", ""}) {
		t.Fatalf("reasoning summary requested as %q for subscription and API key", summaries)
	}
}
