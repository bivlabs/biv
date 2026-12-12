package openai_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func traceEvents(t *testing.T, name string) []string {
	t.Helper()
	data, err := os.ReadFile("testdata/codex-trace/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func streamTurn(t *testing.T, events []string) (provider.Turn, error) {
	t.Helper()
	client := wireClient(t, func(w http.ResponseWriter, _ *http.Request) { sendEvents(t, w, events...) })
	in := input(provider.OAuth)
	in.WebSearch = &provider.WebSearch{Limit: 4}
	return client.Complete(t.Context(), in, nil)
}

func nativeTypes(turn provider.Turn) []string {
	var kinds []string
	if turn.Native != nil {
		for _, block := range turn.Native.Blocks {
			var item struct{ Type string }
			if json.Unmarshal(block, &item) == nil {
				kinds = append(kinds, item.Type)
			}
		}
	}
	return kinds
}

func TestRealChatGPTStreamsParse(t *testing.T) {
	for _, test := range []struct {
		file, text, native string
	}{
		{"plain.jsonl", "OK", "message"},
		{"search-1.jsonl", "Go 공식 사이트에서 최신 안정 버전을 확인하겠습니다.", "reasoning,message"},
		{"search-2.jsonl", "", "reasoning"},
		{"search-3.jsonl", "웹 검색으로 확인한 최신 안정 버전: **Go 1.27.4** — https://go.dev/dl/ (추가 확인 생략; 최신 버전은 변경될 수 있음).", "reasoning,message"},
	} {
		t.Run(test.file, func(t *testing.T) {
			turn, err := streamTurn(t, traceEvents(t, test.file))
			if err != nil {
				t.Fatal(err)
			}
			if turn.Text != test.text || len(turn.ToolCalls) != 0 || strings.Join(nativeTypes(turn), ",") != test.native {
				t.Fatalf("turn text %q, calls %v, provider state %v", turn.Text, turn.ToolCalls, nativeTypes(turn))
			}
		})
	}
}

func hostedTrace(t *testing.T, change func(kind string, event map[string]any) []map[string]any) []string {
	t.Helper()
	search := []map[string]any{
		{"type": "response.output_item.added", "output_index": 1, "item": map[string]any{"id": "ws_1", "type": "web_search_call", "status": "in_progress"}},
		{"type": "response.web_search_call.searching", "output_index": 1, "item_id": "ws_1"},
		{"type": "response.output_item.done", "output_index": 1, "item": map[string]any{"id": "ws_1", "type": "web_search_call", "status": "completed",
			"action": map[string]any{"type": "search", "queries": []any{"latest stable Go release"}}}},
		{"type": "response.output_item.added", "output_index": 2, "item": map[string]any{"id": "ws_2", "type": "web_search_call", "status": "in_progress"}},
		{"type": "response.output_item.done", "output_index": 2, "item": map[string]any{"id": "ws_2", "type": "web_search_call", "status": "completed",
			"action": map[string]any{"type": "open_page", "url": "https://go.dev/dl/"}}},
	}
	var lines []string
	add := func(events ...map[string]any) {
		for _, event := range events {
			data, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			lines = append(lines, string(data))
		}
	}
	for _, line := range traceEvents(t, "search-3.jsonl") {
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		kind, _ := event["type"].(string)
		if index, ok := event["output_index"].(float64); ok && index == 1 {
			event["output_index"] = 3
		}
		add(change(kind, event)...)
		if item, _ := event["item"].(map[string]any); kind == "response.output_item.done" && item["type"] == "reasoning" {
			add(search...)
		}
	}
	return lines
}

func keep(_ string, event map[string]any) []map[string]any { return []map[string]any{event} }

func output(event map[string]any) []any {
	return event["response"].(map[string]any)["output"].([]any)
}

func TestAHostedSearchTurnEndsLikeTheCodexClient(t *testing.T) {
	const answer = "웹 검색으로 확인한 최신 안정 버전: **Go 1.27.4** — https://go.dev/dl/ (추가 확인 생략; 최신 버전은 변경될 수 있음)."
	for _, test := range []struct {
		name   string
		change func(string, map[string]any) []map[string]any
	}{
		{"output without the searches", keep},
		{"empty output", func(kind string, event map[string]any) []map[string]any {
			if kind == "response.completed" {
				event["response"].(map[string]any)["output"] = []any{}
			}
			return []map[string]any{event}
		}},
		{"a search that never finished", func(kind string, event map[string]any) []map[string]any {
			if kind == "response.metadata" {
				return []map[string]any{event, {"type": "response.output_item.added", "output_index": 4,
					"item": map[string]any{"id": "ws_3", "type": "web_search_call", "status": "in_progress"}}}
			}
			return []map[string]any{event}
		}},
		{"output with other text", func(kind string, event map[string]any) []map[string]any {
			if kind == "response.completed" {
				for _, item := range output(event) {
					if item := item.(map[string]any); item["type"] == "message" {
						item["content"] = []any{map[string]any{"type": "output_text", "text": "Rendered otherwise.", "annotations": []any{}}}
					}
				}
			}
			return []map[string]any{event}
		}},
		{"message finished only by the output", func(kind string, event map[string]any) []map[string]any {
			if item, _ := event["item"].(map[string]any); kind == "response.output_item.done" && item["type"] == "message" {
				return nil
			}
			return []map[string]any{event}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			turn, err := streamTurn(t, hostedTrace(t, test.change))
			if err != nil {
				t.Fatal(err)
			}
			if turn.Text != answer || strings.Join(nativeTypes(turn), ",") != "reasoning,web_search_call,web_search_call,message" ||
				len(turn.Hosted) != 2 || string(turn.Hosted[0].Call.Arguments) != `{"queries":["latest stable Go release"],"type":"search"}` ||
				!strings.Contains(string(turn.Hosted[1].Call.Arguments), "open_page") {
				t.Fatalf("turn text %q, provider state %v, hosted %+v", turn.Text, nativeTypes(turn), turn.Hosted)
			}
		})
	}
}

func TestAnOutputItemNeverStreamedTakesAFreeSlot(t *testing.T) {
	turn, err := streamTurn(t, []string{
		`{"type":"response.output_item.done","output_index":0,"item":{"id":"msg","type":"message","status":"completed","content":[{"type":"output_text","text":"Calling.","annotations":[]}]}}`,
		`{"type":"response.completed","response":{"status":"completed","output":[{"id":"fc","type":"function_call","status":"completed","call_id":"c","name":"f","arguments":"{}"},{"id":"msg","type":"message","status":"completed","content":[{"type":"output_text","text":"Calling.","annotations":[]}]}]}}`,
	})
	if err != nil || turn.Text != "Calling." || len(turn.ToolCalls) != 1 || strings.Join(nativeTypes(turn), ",") != "message,function_call" {
		t.Fatalf("turn %+v, provider state %v: %v", turn, nativeTypes(turn), err)
	}
}

func TestAnUnfinishedStreamSaysWhichCheckFoundIt(t *testing.T) {
	for _, test := range []struct {
		name   string
		events []string
		reason string
	}{
		{"unfinished message", []string{
			`{"type":"response.output_text.delta","output_index":0,"content_index":0,"item_id":"msg","delta":"Part"}`,
			`{"type":"response.completed","response":{"status":"completed","output":[]}}`,
		}, "output item 0 () never finished"},
		{"no completion", []string{
			`{"type":"response.output_text.delta","output_index":0,"content_index":0,"item_id":"msg","delta":"Part"}`,
		}, "the stream ended before response.completed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := streamTurn(t, test.events)
			if !errors.Is(err, provider.ErrIncompleteStream) || !strings.Contains(err.Error(), test.reason) {
				t.Fatalf("want %q, got %v", test.reason, err)
			}
		})
	}
}
