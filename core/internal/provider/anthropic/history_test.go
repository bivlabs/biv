package anthropic_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

const workArgs = `{"version":1,"public_answer":"Public reply.","disposition":{"kind":"answered","summary_quote":"Public reply.","remaining":[],"decisions":[],"evidence":[]}}`

func TestWorkBlockNeverEntersProgressOrSignedHistory(t *testing.T) {
	const private = `{"type":"tool_use","id":"private-call","name":"pp_work_disposition_v1","input":{}}`
	const real = `{"type":"tool_use","id":"real","name":"read","input":{}}`
	const thinking = `{"type":"thinking","signature":"signed-left","thinking":"left"}`
	const redacted = `{"type":"redacted_thinking","data":"opaque-right"}`
	const ordinary = `{"type":"text","text":"Public reply."}`
	for _, tc := range []struct {
		name             string
		blocks           []string
		args, reason     string
		offer, collision bool
		text             string
		meta             bool
		realID           string
		history          []string
		fail             error
	}{
		{"signed", []string{thinking, private, redacted}, workArgs, "tool_use", true, false, "Public reply.", true, "", []string{"thinking", "text", "redacted_thinking"}, nil},
		{"reserved only", []string{private}, workArgs, "tool_use", true, false, "Public reply.", true, "", []string{"text"}, nil},
		{"invalid disposition", []string{private}, `{"public_answer":"Public reply.","disposition":false}`, "tool_use", true, false, "Public reply.", false, "", []string{"text"}, nil},
		{"incomplete arguments", []string{private}, `{"public_answer":"Public reply."`, "tool_use", true, false, "", false, "", nil, nil},
		{"unoffered", []string{private}, workArgs, "tool_use", false, false, "", false, "", nil, nil},
		{"collision", []string{private}, workArgs, "tool_use", true, true, "", false, "private-call", []string{"tool_use"}, nil},
		{"mixed", []string{thinking, private, real, ordinary}, workArgs, "tool_use", true, false, "Public reply.", false, "real", []string{"thinking", "tool_use", "text"}, nil},
		{"mixed recovered body", []string{thinking, private, real}, workArgs, "tool_use", true, false, "Public reply.", false, "real", []string{"thinking", "text", "tool_use"}, nil},
		{"body wins", []string{private, `{"type":"text","text":"No."}`}, workArgs, "tool_use", true, false, "No.", false, "", []string{"text"}, nil},
		{"oversize", []string{private, ordinary}, strings.Repeat(" ", 4<<20) + workArgs, "tool_use", true, false, "Public reply.", false, "", []string{"text"}, nil},
		{"cut", []string{private}, workArgs, "max_tokens", true, false, "", false, "", nil, provider.ErrOutputLimit},
		{"wire stop conflict", []string{private}, workArgs, "end_turn", true, false, "", false, "", nil, provider.ErrIncompleteStream},
		{"unsigned", []string{private, `{"type":"thinking"}`}, workArgs, "tool_use", true, false, "", false, "", nil, provider.ErrIncompleteStream},
		{"duplicate id", []string{private, strings.Replace(real, `"real"`, `"private-call"`, 1)}, workArgs, "tool_use", true, false, "", false, "", nil, provider.ErrIncompleteStream},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := input(provider.APIKey)
			in.WorkDisposition = tc.offer
			if tc.collision {
				in.Tools = []provider.Tool{{Name: provider.WorkDispositionName, Description: "ordinary", Parameters: json.RawMessage(`{"type":"object"}`)}}
			}
			calls := 0
			client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				var body struct {
					Tools    []struct{ Name, Description string }
					Choice   json.RawMessage `json:"tool_choice"`
					Messages []struct {
						Role    string
						Content []json.RawMessage
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if calls == 1 {
					if (len(body.Tools) == 1) != tc.offer || body.Choice != nil || tc.offer && (body.Tools[0].Name != provider.WorkDispositionName || (body.Tools[0].Description == "ordinary") != tc.collision) {
						t.Error("wrong work offer")
					}
					wire := []string{start}
					for i, b := range tc.blocks {
						wire = append(wire, fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":%s}`, i, b))
						if b == private {
							q, _ := json.Marshal(tc.args)
							wire = append(wire, fmt.Sprintf(`{"type":"content_block_delta","index":%d,"delta":{"type":"input_json_delta","partial_json":%s}}`, i, q))
						}
						wire = append(wire, fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, i))
					}
					events(t, w, append(wire, fmt.Sprintf(`{"type":"message_delta","delta":{"stop_reason":"%s"}}`, tc.reason), stop)...)
					return
				}
				var types []string
				for _, m := range body.Messages {
					if m.Role != "assistant" {
						continue
					}
					for _, raw := range m.Content {
						var b struct{ Type, Text, ID, Signature, Data string }
						if err := json.Unmarshal(raw, &b); err != nil {
							t.Error(err)
							return
						}
						types = append(types, b.Type)
						switch b.Type {
						case "text":
							if b.Text != tc.text {
								t.Errorf("replayed body %q", b.Text)
							}
						case "thinking":
							if b.Signature != "signed-left" {
								t.Error("signature changed")
							}
						case "redacted_thinking":
							if b.Data != "opaque-right" {
								t.Error("opaque data changed")
							}
						case "tool_use":
							if b.ID != tc.realID {
								t.Error("private call replayed")
							}
						}
					}
				}
				if !slices.Equal(types, tc.history) {
					t.Errorf("assistant blocks %q want %q", types, tc.history)
				}
				events(t, w, start, end, stop)
			})
			var shown []string
			var progress []provider.Progress
			ctx := provider.WithProgress(t.Context(), func(p provider.Progress) error { progress = append(progress, p); return nil })
			turn, err := client.Complete(ctx, in, func(s string) error { shown = append(shown, s); return nil })
			if !errors.Is(err, tc.fail) || calls != 1 || turn.Text != tc.text || (turn.WorkDisposition != nil) != tc.meta || strings.Join(shown, "") != tc.text || len(shown) > 1 {
				t.Fatalf("turn text=%q, disposition=%v emitted=%q requests=%d err=%v", turn.Text, turn.WorkDisposition, shown, calls, err)
			}
			for _, p := range progress {
				if p.CallID != tc.realID {
					t.Fatalf("private progress escaped: %s", p.CallID)
				}
			}
			if tc.fail != nil {
				return
			}
			if tc.realID != "" {
				if len(turn.ToolCalls) != 1 || turn.ToolCalls[0].ID != tc.realID || len(progress) < 2 {
					t.Fatalf("real call lost: %+v", turn.ToolCalls)
				}
			} else if len(progress) != 0 || len(turn.ToolCalls) != 0 {
				t.Fatalf("non-executable work produced %d calls and %d reports", len(turn.ToolCalls), len(progress))
			}
			if len(tc.blocks) == 1 && tc.blocks[0] == private && !tc.collision && turn.Native != nil {
				t.Fatal("reserved-only response retained native state")
			}
			in.Messages = append(in.Messages, provider.Message{Role: provider.Assistant, Native: turn.Native, Content: turn.Text, ToolCalls: turn.ToolCalls})
			if tc.realID != "" {
				in.Messages = append(in.Messages, provider.Message{Role: provider.ToolRole, ToolCallID: tc.realID, Content: "real result"})
			}
			in.Messages = append(in.Messages, provider.Message{Role: provider.User, Content: "Continue."})
			if _, err := client.Complete(ctx, in, nil); err != nil || calls != 2 {
				t.Fatalf("explicit continuation: %d requests, %v", calls, err)
			}
		})
	}
}

func TestToolContinuationPreservesThinkingSignature(t *testing.T) {
	for _, thought := range []string{"fixture thought", ""} {
		t.Run(thought, func(t *testing.T) { testThinkingContinuation(t, thought) })
	}
}

func testThinkingContinuation(t *testing.T, thought string) {
	t.Helper()
	in := input(provider.APIKey)
	calls := 0
	client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			events(t, w, start,
				`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"`+thought+`"}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"signed-fixture"}}`,
				`{"type":"content_block_stop","index":0}`,
				`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"c","name":"read_file","input":{"path":"a"}}}`,
				`{"type":"content_block_stop","index":1}`,
				`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":4}}`, stop)
			return
		}
		var body struct {
			Messages []struct {
				Content []struct {
					Type      string  `json:"type"`
					Thinking  *string `json:"thinking"`
					Signature string  `json:"signature"`
					ID        string  `json:"id"`
				} `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if len(body.Messages) != 3 || len(body.Messages[1].Content) != 2 {
			t.Errorf("unexpected continuation: %+v", body)
		} else if blocks := body.Messages[1].Content; blocks[0].Thinking == nil || *blocks[0].Thinking != thought ||
			blocks[0].Signature != "signed-fixture" || blocks[1].ID != "c" {
			t.Errorf("signature or tool identity lost: %+v", blocks)
		}
		events(t, w, start, textStart, textDelta, blockStop, end, stop)
	})
	first, err := client.Complete(t.Context(), in, nil)
	if err != nil {
		t.Fatal(err)
	}
	in.Messages = append(in.Messages,
		provider.Message{Role: provider.Assistant, ToolCalls: first.ToolCalls, Native: first.Native},
		provider.Message{Role: provider.ToolRole, ToolCallID: "c", Content: "file"},
	)
	if _, err := client.Complete(t.Context(), in, nil); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyEmptyThinkingReplayPreservesSignatureAndUnknownFields(t *testing.T) {
	raw := json.RawMessage(`{"type":"thinking","signature":"opaque","native_future":{"x":7}}`)
	original := string(raw)
	in := input(provider.APIKey)
	in.Messages = append(in.Messages,
		provider.Message{Role: provider.Assistant, Native: &provider.NativeState{Provider: provider.Anthropic, Blocks: []json.RawMessage{raw}}},
		provider.Message{Role: provider.User, Content: "continue"},
	)
	client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Content []map[string]json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if len(body.Messages) != 3 || len(body.Messages[1].Content) != 1 {
			t.Error("legacy thinking history was discarded")
			return
		}
		block := body.Messages[1].Content[0]
		if string(block["thinking"]) != `""` || string(block["signature"]) != `"opaque"` ||
			string(block["native_future"]) != `{"x":7}` {
			t.Errorf("legacy native fields changed: %v", block)
		}
		events(t, w, start, end, stop)
	})
	if _, err := client.Complete(t.Context(), in, nil); err != nil {
		t.Fatal(err)
	}
	if string(in.Messages[1].Native.Blocks[0]) != original {
		t.Fatal("wire repair mutated original journal material")
	}
}

func TestAResultWithoutItsToolUseGoesBackAsText(t *testing.T) {
	in := input(provider.APIKey)
	in.Messages = append(in.Messages,
		provider.Message{Role: provider.User, Content: "Run the agreed checks."},
		provider.Message{Role: provider.ToolRole, ToolCallID: "check-1", Content: `{"exit_code":0,"output":"checked"}`},
		provider.Message{Role: provider.ToolRole, ToolCallID: "check-2", Content: `{"exit_code":1}`, IsError: true},
		provider.Message{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "c", Name: "read_file", Arguments: json.RawMessage(`{"path":"a"}`)}}},
		provider.Message{Role: provider.ToolRole, ToolCallID: "c", Content: "file"},
		provider.Message{Role: provider.ToolRole, ToolCallID: "c", Content: "again"},
		provider.Message{Role: provider.User, Content: "Go on."})
	bodies := make(chan []byte, 1)
	client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		bodies <- data
		events(t, w, start, textStart, textDelta, blockStop, end, stop)
	})
	if _, err := client.Complete(t.Context(), in, nil); err != nil {
		t.Fatal(err)
	}
	var body struct {
		Messages []struct {
			Role    string
			Content []struct {
				Type      string
				ID        string
				ToolUseID string `json:"tool_use_id"`
				Text      string
			}
		}
	}
	if err := json.Unmarshal(<-bodies, &body); err != nil {
		t.Fatal(err)
	}
	uses, results := map[string]bool{}, 0
	var texts []string
	for _, message := range body.Messages {
		for _, block := range message.Content {
			switch block.Type {
			case "tool_use":
				uses[block.ID] = true
			case "tool_result":
				if results++; !uses[block.ToolUseID] {
					t.Fatalf("result %s went without its tool_use: %+v", block.ToolUseID, body.Messages)
				}
			case "text":
				if message.Role == "user" {
					texts = append(texts, block.Text)
				}
			}
		}
	}
	want := []string{"Hello", "Run the agreed checks.", "[engine result check-1]\n{\"exit_code\":0,\"output\":\"checked\"}",
		"[engine result check-2, failed]\n{\"exit_code\":1}", "[engine result c]\nagain", "Go on."}
	if results != 1 || !slices.Equal(texts, want) {
		t.Fatalf("results %d, user texts %q", results, texts)
	}
}
