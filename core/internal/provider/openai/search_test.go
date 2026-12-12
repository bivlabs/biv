package openai_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/openai"
)

type wireBody struct {
	Input []map[string]json.RawMessage `json:"input"`
	Tools []json.RawMessage            `json:"tools"`
}

func capture(t *testing.T, in provider.Input) wireBody {
	t.Helper()
	bodies := make(chan wireBody, 1)
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body wireBody
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		bodies <- body
		sendEvents(t, w, emptyComplete)
	})
	if _, err := client.Complete(t.Context(), in, nil); err != nil {
		t.Fatal(err)
	}
	return <-bodies
}

func TestHostedWebSearchIsOfferedOnlyOnTheSubscription(t *testing.T) {
	if client := openai.New(nil); !client.HostsWebSearch(provider.OAuth) || client.HostsWebSearch(provider.APIKey) {
		t.Fatal("hosted search must be the ChatGPT subscription's only")
	}
	for _, test := range []struct {
		name   string
		mode   provider.AuthMode
		search *provider.WebSearch
		want   bool
	}{
		{"subscription asked", provider.OAuth, &provider.WebSearch{Limit: 4}, true},
		{"subscription not asked", provider.OAuth, nil, false},
		{"api key asked", provider.APIKey, &provider.WebSearch{Limit: 4}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			in := input(test.mode)
			in.Tools = []provider.Tool{{Name: "read", Parameters: json.RawMessage(`{"type":"object"}`)}}
			in.WebSearch = test.search
			body := capture(t, in)
			hosted := slices.ContainsFunc(body.Tools, func(tool json.RawMessage) bool { return string(tool) == `{"type":"web_search"}` })
			if hosted != test.want || len(body.Tools) != 1+map[bool]int{true: 1}[test.want] {
				t.Fatalf("tools %s", body.Tools)
			}
		})
	}
}

func TestHostedSearchItemsBecomeHostedCallsWithTheAnswersCitations(t *testing.T) {
	answer := "Go 1.30 shipped in August. ([go.dev](https://go.dev/doc/devel/release))"
	message, err := json.Marshal(map[string]any{"id": "msg_1", "type": "message", "status": "completed", "role": "assistant",
		"content": []any{map[string]any{"type": "output_text", "text": answer, "annotations": []any{map[string]any{
			"type": "url_citation", "start_index": 0, "end_index": 26, "url": "https://go.dev/doc/devel/release", "title": "Release History"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	client := wireClient(t, func(w http.ResponseWriter, _ *http.Request) {
		sendEvents(t, w,
			`{"type":"response.output_item.added","output_index":0,"item":{"id":"ws_1","type":"web_search_call","status":"in_progress"}}`,
			`{"type":"response.web_search_call.searching","output_index":0,"item_id":"ws_1"}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"id":"ws_1","type":"web_search_call","status":"completed","action":{"type":"search","query":"go release"}}}`,
			`{"type":"response.output_item.added","output_index":1,"item":{"id":"msg_1","type":"message","status":"in_progress","role":"assistant","content":[]}}`,
			`{"type":"response.output_text.delta","output_index":1,"content_index":0,"item_id":"msg_1","delta":"Go 1.30 shipped in August. "}`,
			`{"type":"response.output_item.done","output_index":1,"item":`+string(message)+`}`,
			`{"type":"response.output_item.done","output_index":2,"item":{"id":"ws_2","type":"web_search_call","status":"failed","action":{"type":"open_page","url":"https://blocked.example/"}}}`,
			`{"type":"response.output_item.done","output_index":3,"item":`+workCall("private", strings.ReplaceAll(workArgs, "Public reply.", answer))+`}`,
			`{"type":"response.completed","response":{"status":"completed"}}`)
	})
	var progress []string
	ctx := provider.WithProgress(t.Context(), func(update provider.Progress) error {
		progress = append(progress, strings.Join([]string{string(update.Kind), update.CallID, update.Name, update.Text}, "|"))
		return nil
	})
	in := input(provider.OAuth)
	in.WebSearch = &provider.WebSearch{Limit: 4}
	in.WorkDisposition = true
	turn, err := client.Complete(ctx, in, nil)
	if err != nil {
		t.Fatal(err)
	}
	if turn.WorkDisposition != nil || turn.Text != answer || len(turn.ToolCalls) != 0 || turn.Native == nil || len(turn.Native.Blocks) != 3 || len(turn.Hosted) != 2 {
		t.Fatalf("turn %+v", turn)
	}
	search, opened := turn.Hosted[0], turn.Hosted[1]
	if search.Call.ID != "ws_1" || search.Call.Name != "web_search" || !search.Call.Hosted || search.Failed ||
		string(search.Call.Arguments) != `{"type":"search","query":"go release"}` {
		t.Fatalf("search %+v", search)
	}
	var result struct {
		Status    string `json:"status"`
		Citations []struct{ URL, Title, Text string }
	}
	if err := json.Unmarshal([]byte(search.Result), &result); err != nil || result.Status != "completed" || len(result.Citations) != 1 ||
		result.Citations[0].URL != "https://go.dev/doc/devel/release" || result.Citations[0].Text != "Go 1.30 shipped in August." {
		t.Fatalf("search result %s: %v", search.Result, err)
	}
	if !opened.Failed || opened.Call.ID != "ws_2" || !strings.Contains(string(opened.Call.Arguments), "open_page") {
		t.Fatalf("a failed open was taken as %+v", opened)
	}
	start := string(provider.ProgressToolCall) + "|ws_1|web_search|"
	if len(progress) < 3 || progress[0] != start || !strings.Contains(progress[1], `"query":"go release"`) ||
		progress[2] != string(provider.ProgressToolCallDone)+"|ws_1||" {
		t.Fatalf("progress %q", progress)
	}
}

func hostedHistory(native bool) []provider.Message {
	action := `{"type":"search","query":"go release"}`
	main := provider.Message{Role: provider.Assistant, Content: "Go 1.30 shipped."}
	if native {
		main.Native = &provider.NativeState{Provider: provider.OpenAI, Blocks: []json.RawMessage{
			json.RawMessage(`{"id":"ws_1","type":"web_search_call","status":"completed","action":` + action + `}`),
			json.RawMessage(`{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Go 1.30 shipped.","annotations":[]}]}`),
		}}
	}
	return []provider.Message{
		{Role: provider.User, Content: "When did Go 1.30 ship?"},
		{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "ws_1", Name: "web_search", Arguments: json.RawMessage(action), Hosted: true}}},
		{Role: provider.ToolRole, ToolCallID: "ws_1", Content: `{"status":"completed","citations":[{"url":"https://go.dev/doc/devel/release"}]}`},
		main,
		{Role: provider.User, Content: "And Go 1.31?"},
	}
}

func TestTheNextTurnReplaysAHostedSearchAsTheProvidersOwnRecord(t *testing.T) {
	in := input(provider.OAuth)
	in.WebSearch = &provider.WebSearch{Limit: 4}
	in.Messages = hostedHistory(true)
	body := capture(t, in)
	var kinds []string
	for _, item := range body.Input {
		kinds = append(kinds, string(item["type"]))
	}
	if want := []string{`"message"`, `"web_search_call"`, `"message"`, `"message"`}; !slices.Equal(kinds, want) {
		t.Fatalf("input items %v, want %v", kinds, want)
	}
	if _, stored := body.Input[1]["id"]; stored || string(body.Input[1]["action"]) != `{"type":"search","query":"go release"}` ||
		string(body.Input[2]["id"]) != `"msg_1"` {
		t.Fatalf("replayed search %v and answer %v", body.Input[1], body.Input[2])
	}
}

func TestAHostedSearchWithoutItsRecordGoesBackAsText(t *testing.T) {
	in := input(provider.OAuth)
	in.Messages = hostedHistory(false)
	body := capture(t, in)
	if len(body.Input) != 4 {
		t.Fatalf("input items %v", body.Input)
	}
	for _, item := range body.Input {
		if kind := string(item["type"]); kind != `"message"` {
			t.Fatalf("a hosted call went back as %s", kind)
		}
	}
	var content []struct{ Text string }
	if err := json.Unmarshal(body.Input[1]["content"], &content); err != nil || string(body.Input[1]["role"]) != `"assistant"` ||
		!strings.HasPrefix(content[0].Text, `[hosted web_search {"type":"search","query":"go release"}]`) ||
		!strings.Contains(content[0].Text, "https://go.dev/doc/devel/release") {
		t.Fatalf("hosted search as text: %v %v", body.Input[1], err)
	}
}
