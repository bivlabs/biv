package openai_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

const workArgs = `{"version":1,"public_answer":"Public reply.","disposition":{"kind":"answered","summary_quote":"Public reply.","remaining":[],"decisions":[],"evidence":[]}}`

func workCall(id, args string) string {
	quoted, _ := json.Marshal(args)
	return fmt.Sprintf(`{"type":"function_call","name":"pp_work_disposition_v1","id":"item-%s","call_id":"%s","arguments":%s}`, id, id, quoted)
}

func workComplete(items ...string) string {
	return `{"type":"response.completed","response":{"status":"completed","output":[` + strings.Join(items, ",") + `]}}`
}

func TestWorkReplyIsSeparatedBeforeProgressAndReplayedOnce(t *testing.T) {
	for _, mode := range []provider.AuthMode{provider.APIKey, provider.OAuth} {
		t.Run(string(mode), func(t *testing.T) {
			in := input(mode)
			in.WorkDisposition = true
			calls := 0
			client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				var body struct {
					Input  []json.RawMessage
					Tools  []struct{ Name string }
					Choice json.RawMessage `json:"tool_choice"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if calls == 1 {
					if len(body.Tools) != 1 || body.Tools[0].Name != provider.WorkDispositionName || body.Choice != nil {
						t.Error("optional work item not offered")
					}
					item := workCall("private", workArgs)
					left := `{"type":"reasoning","id":"left","encrypted_content":"opaque-left","future":7}`
					right := `{"type":"reasoning","id":"right","encrypted_content":"opaque-right"}`
					sendEvents(t, w, `{"type":"response.output_item.done","output_index":0,"item":`+left+`}`,
						`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"item-private","call_id":"private"}}`,
						`{"type":"response.function_call_arguments.delta","output_index":1,"delta":"{\"version\":"}`,
						`{"type":"response.output_item.done","output_index":1,"item":`+item+`}`,
						`{"type":"response.output_item.done","output_index":2,"item":`+right+`}`, workComplete(right, item, left))
					return
				}
				want := []string{`{"type":"reasoning","id":"left","encrypted_content":"opaque-left","future":7}`, `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Public reply."}]}`, `{"type":"reasoning","id":"right","encrypted_content":"opaque-right"}`}
				if len(body.Input) != 5 || !slices.EqualFunc(body.Input[1:4], want, func(a json.RawMessage, b string) bool { return string(a) == b }) {
					t.Errorf("public replay or opaque order changed: %s", body.Input)
				}
				sendEvents(t, w, emptyComplete)
			})
			ctx := provider.WithProgress(t.Context(), func(p provider.Progress) error { t.Errorf("private progress escaped: %+v", p); return nil })
			var shown []string
			first, err := client.Complete(ctx, in, func(s string) error { shown = append(shown, s); return nil })
			if err != nil || first.WorkDisposition == nil || first.WorkDisposition.Kind != "answered" || first.Text != "Public reply." || len(first.ToolCalls)+len(first.Hosted) != 0 || !slices.Equal(shown, []string{first.Text}) || calls != 1 {
				t.Fatalf("reserved-only completion: %+v shown=%q requests=%d err=%v", first, shown, calls, err)
			}
			in.WorkDisposition = false
			in.Messages = append(in.Messages, provider.Message{Role: provider.Assistant, Content: first.Text, Native: first.Native}, provider.Message{Role: provider.User, Content: "Continue."})
			if _, err := client.Complete(ctx, in, nil); err != nil || calls != 2 {
				t.Fatalf("explicit continuation: %d requests, %v", calls, err)
			}
		})
	}
}

func TestWorkEnvelopePreservesOnlyUnambiguousPublicText(t *testing.T) {
	replace := func(old, new string) string { return strings.Replace(workArgs, old, new, 1) }
	refusal := `{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":"Public reply."}]}`
	for _, tc := range []struct {
		name     string
		args     []string
		ordinary string
		text     string
		meta     bool
	}{
		{"refusal", nil, refusal, "Public reply.", false},
		{"private only", []string{workArgs}, "", "Public reply.", true},
		{"exact", []string{workArgs}, refusal, "Public reply.", true},
		{"mismatch", []string{replace("Public reply.", "Public reply. ")}, refusal, "Public reply.", false},
		{"malformed disposition", []string{`{"public_answer":"Public reply.","disposition":null}`}, "", "Public reply.", false},
		{"nested duplicate", []string{replace(`"kind":`, `"kind":"blocked","kind":`)}, "", "Public reply.", false},
		{"duplicate public", []string{replace(`"public_answer":`, `"public_answer":"Public reply.","public_answer":`)}, "", "", false},
		{"unknown nested key", []string{replace(`"kind":`, `"Kind":"answered","kind":`)}, "", "Public reply.", false},
		{"incomplete", []string{strings.TrimSuffix(workArgs, "}")}, "", "", false},
		{"same", []string{workArgs, workArgs}, "", "Public reply.", false},
		{"different", []string{workArgs, replace("Public reply.", "Other.")}, "", "", false},
		{"indeterminate", []string{workArgs, "{"}, "", "", false},
		{"null array", []string{replace(`"remaining":[]`, `"remaining":null`)}, "", "Public reply.", false},
		{"integer version", []string{replace(`"version":1`, `"version":1.0`)}, "", "Public reply.", false},
		{"partial without remainder", []string{replace("answered", "partial")}, "", "Public reply.", false},
		{"owner selector cannot claim tool", []string{replace(`"decisions":[]`, `"decisions":[{"source":"owner_input","quote":"yes","tool_call_id":"ask"}]`)}, "", "Public reply.", false},
		{"evidence cannot claim outcome", []string{replace(`"evidence":[]`, `"evidence":[{"tool_call_id":"x","outcome":"applied"}]`)}, "", "Public reply.", false},
		{"summary byte limit", []string{replace(`"summary_quote":"Public reply."`, `"summary_quote":"`+strings.Repeat("é", 257)+`"`)}, "", "Public reply.", false},
		{"aggregate overflow", []string{workArgs + strings.Repeat(" ", 2<<20), workArgs + strings.Repeat(" ", 2<<20)}, "", "", false},
		{"oversize disposition", []string{replace(`"kind":`, strings.Repeat(" ", 64<<10)+`"kind":`)}, "", "Public reply.", false},
		{"oversize arguments", []string{workArgs + strings.Repeat(" ", 4<<20)}, refusal, "Public reply.", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, mode := range []provider.AuthMode{provider.APIKey, provider.OAuth} {
				t.Run(string(mode), func(t *testing.T) {
					in := input(mode)
					in.WorkDisposition = true
					var items []string
					for i, arg := range tc.args {
						items = append(items, workCall(fmt.Sprint(i), arg))
					}
					if tc.ordinary != "" {
						items = append(items, tc.ordinary)
					}
					calls := 0
					client := wireClient(t, func(w http.ResponseWriter, _ *http.Request) { calls++; sendEvents(t, w, workComplete(items...)) })
					var shown []string
					turn, err := client.Complete(provider.WithProgress(t.Context(), func(p provider.Progress) error { t.Error("unexpected progress", p.Kind); return nil }), in, func(s string) error { shown = append(shown, s); return nil })
					if err != nil || calls != 1 || turn.Text != tc.text || (turn.WorkDisposition != nil) != tc.meta || len(turn.ToolCalls)+len(turn.Hosted) != 0 || (turn.Native != nil) != (tc.ordinary != "") || strings.Join(shown, "") != tc.text || len(shown) > 1 {
						t.Fatalf("text=%q metadata=%v shown=%q requests=%d err=%v", turn.Text, turn.WorkDisposition, shown, calls, err)
					}
				})
			}
		})
	}
}

func TestStatelessToolRoundTripPreservesReasoningAndAssistantPhase(t *testing.T) {
	in := input(provider.APIKey)
	in.WorkDisposition = true
	calls := 0
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			sendEvents(t, w, `{"type":"response.output_item.done","output_index":3,"item":`+workCall("private", strings.ReplaceAll(workArgs, "Public reply.", "Checking"))+`}`)
			sendEvents(t, w, `{"type":"response.completed","response":{"status":"completed","output":[{"id":"rs","type":"reasoning","summary":[],"encrypted_content":"opaque-fixture"},{"id":"msg","type":"message","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"Checking"}]},{"id":"fc","type":"function_call","call_id":"c","name":"read_file","arguments":"{\"path\":\"a\"}"}]}}`)
			return
		}
		var body struct {
			Input []struct {
				Type      string `json:"type"`
				Encrypted string `json:"encrypted_content"`
				Phase     string `json:"phase"`
				CallID    string `json:"call_id"`
			} `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if len(body.Input) != 5 || body.Input[1].Encrypted != "opaque-fixture" ||
			body.Input[2].Phase != "commentary" || body.Input[3].CallID != "c" ||
			body.Input[4].Type != "function_call_output" {
			t.Errorf("stateless continuation lost provider state: %+v", body.Input)
		}
		sendEvents(t, w, emptyComplete)
	})
	first, err := client.Complete(t.Context(), in, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.WorkDisposition != nil || first.Text != "Checking" || len(first.ToolCalls) != 1 || first.ToolCalls[0].ID != "c" {
		t.Fatalf("mixed real call: %+v", first)
	}
	in.Messages = append(in.Messages,
		provider.Message{Role: provider.Assistant, Content: first.Text, ToolCalls: first.ToolCalls, Native: first.Native},
		provider.Message{Role: provider.ToolRole, ToolCallID: "c", Content: "file"},
	)
	if _, err := client.Complete(t.Context(), in, nil); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("requests = %d", calls)
	}
}

func TestAResultWithoutItsCallGoesBackAsText(t *testing.T) {
	in := input(provider.OAuth)
	in.Messages = append(in.Messages,
		provider.Message{Role: provider.User, Content: "Run the agreed checks."},
		provider.Message{Role: provider.ToolRole, ToolCallID: "check-1", Content: `{"exit_code":0,"output":"checked"}`},
		provider.Message{Role: provider.ToolRole, ToolCallID: "check-2", Content: `{"exit_code":1}`, IsError: true},
		provider.Message{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "c", Name: "read_file", Arguments: json.RawMessage(`{"path":"a"}`)}}},
		provider.Message{Role: provider.ToolRole, ToolCallID: "c", Content: "file"},
		provider.Message{Role: provider.ToolRole, ToolCallID: "c", Content: "again"},
		provider.Message{Role: provider.User, Content: "Go on."})
	body := capture(t, in)
	calls, outputs := map[string]bool{}, 0
	var texts []string
	for _, item := range body.Input {
		var id string
		if raw := item["call_id"]; raw != nil {
			if err := json.Unmarshal(raw, &id); err != nil {
				t.Fatal(err)
			}
		}
		switch string(item["type"]) {
		case `"function_call"`:
			calls[id] = true
		case `"function_call_output"`:
			if outputs++; !calls[id] {
				t.Fatalf("output %s went without its call: %v", id, body.Input)
			}
		case `"message"`:
			var content []struct{ Text string }
			if err := json.Unmarshal(item["content"], &content); err != nil {
				t.Fatal(err)
			}
			if string(item["role"]) == `"user"` {
				texts = append(texts, content[0].Text)
			}
		}
	}
	want := []string{"hello", "Run the agreed checks.", "[engine result check-1]\n{\"exit_code\":0,\"output\":\"checked\"}",
		"[engine result check-2, failed]\n{\"exit_code\":1}", "[engine result c]\nagain", "Go on."}
	if outputs != 1 || !slices.Equal(texts, want) {
		t.Fatalf("outputs %d, user texts %q", outputs, texts)
	}
}
