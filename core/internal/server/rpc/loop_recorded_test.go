package rpc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestRecordedLoop(t *testing.T) {
	recordLoop(t, "loop", "turn-undo", func(t *testing.T, lang present.Lang, run core.Run) []core.Event {
		page, step := "Put the guide back, then open it.", "Restore the guide"
		if lang == present.Korean {
			page, step = "안내 파일을 되돌리고 열어 봐요.", "안내 파일 되돌리기"
		}
		end := run
		end.State = core.Completed
		files := []string{"guide.html"}
		return []core.Event{
			{Kind: "state", Run: &run}, {Kind: "save_point", SavePoint: &core.SavePoint{Root: "/work/guide"}},
			{Kind: "brief", Brief: &looprules.Brief{PlanPage: page}},
			{Kind: "todo", Todo: []looprules.Todo{{ID: "restore", Title: step, Status: looprules.Doing}}},
			{Kind: "research_read", ResearchRead: &core.ResearchRead{URLs: []string{"https://docs.example.org/guide"}}},
			{Kind: "turn_undo", TurnUndo: &core.TurnUndo{Target: "turn-before", Files: files, Commit: "restored"}},
			{Kind: "todo", Todo: []looprules.Todo{{ID: "restore", Title: step, Status: looprules.Done}}},
			{Kind: "browser_read", BrowserRead: &core.BrowserRead{Operation: "observe"}},
			{Kind: "turn_range", TurnRange: &core.TurnRange{Commits: 1, Files: files}},
			{Kind: "research_notice", ResearchSummary: &core.ResearchSummary{Count: 1, Hosts: []string{"docs.example.org"}}},
			{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{}},
			{Kind: "state", Run: &end},
		}
	})
}

func TestRecordedLoopPlanUsage(t *testing.T) {
	recordLoop(t, "loop-plan-usage", "turn-guide", func(t *testing.T, lang present.Lang, run core.Run) []core.Event {
		run.Request.Provider, run.Request.Auth = provider.OpenAI, provider.OAuth
		end := run
		end.State = core.Completed
		reset := run.CreatedAt.Add(time.Hour)
		start := &core.PlanReading{Provider: "openai", ObservedAt: run.CreatedAt,
			Previous: &core.PlanObservation{ObservedAt: run.CreatedAt.Add(-time.Minute),
				Windows: []quota.Window{{Name: "primary", UsedPercent: 5.5, ResetAt: &reset}}},
			Windows:   []quota.Window{{Name: "primary", UsedPercent: 7, ResetAt: &reset}},
			Elsewhere: &p.PlanActivity{Window: "primary", AgeMS: 60000, UsedPercent: 1.5}}
		last := &core.PlanReading{Provider: "openai", ObservedAt: run.CreatedAt.Add(time.Minute),
			Windows: []quota.Window{{Name: "primary", UsedPercent: 9, ResetAt: &reset}}}
		text := "Update the guide."
		if lang == present.Korean {
			text = "안내 파일을 수정해 줘."
		}
		return []core.Event{
			{Kind: "state", Run: &run},
			{Kind: "message", Message: &provider.Message{Role: provider.User, Content: text}, PlanReading: start},
			{Kind: "turn_range", TurnRange: &core.TurnRange{Commits: 1, Files: []string{"guide.html"}}},
			{Kind: "browser_read", BrowserRead: &core.BrowserRead{Operation: "observe"}},
			{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{}, PlanReading: last},
			{Kind: "state", Run: &end},
		}
	})
}

func recordLoop(t *testing.T, name string, id core.RunID, scenario func(*testing.T, present.Lang, core.Run) []core.Event) {
	for _, lang := range []present.Lang{present.English, present.Korean} {
		t.Run(string(lang), func(t *testing.T) {
			trace := traceLoop(t, lang, id, scenario)
			path := filepath.Join("../../../protocol/testdata/flows", name+"-"+string(lang)+".jsonl")
			if os.Getenv("BIV_LOOP_RECORDINGS_UPDATE") == "1" {
				if err := os.WriteFile(path, trace, 0644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(want, trace) {
				t.Fatalf("live loop frames differ from %s", path)
			}
		})
	}
}

func traceLoop(t *testing.T, lang present.Lang, id core.RunID, scenario func(*testing.T, present.Lang, core.Run) []core.Event) []byte {
	t.Helper()
	f := engineView(t, viewModel{})
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	v := f.view
	if err := RegisterThreads(f.server, v, service.NewThreads(f.engine, lang)); err != nil {
		t.Fatal(err)
	}
	v.index.header(core.Run{ID: "turn-before", SessionID: "guide", SessionIndex: 1, State: core.Completed,
		Request: core.Request{Workspace: "/work/guide"}, CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Minute)})
	client, server := net.Pipe()
	done := make(chan struct{})
	go func() { defer close(done); f.server.connection(t.Context(), server) }()
	defer func() { client.Close(); <-done }()
	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	screen := viewPeer{client, bufio.NewReader(client), done}
	var trace bytes.Buffer
	trace.WriteString("{\"conn\":\"a\",\"event\":\"connect\"}\n")
	record := func(dir string, m p.Message) {
		t.Helper()
		if m.Error != nil {
			t.Fatal(m.Error)
		}
		m.JSONRPC = "2.0"
		if err := json.NewEncoder(&trace).Encode(map[string]any{"conn": "a", "dir": dir, "msg": m}); err != nil {
			t.Fatal(err)
		}
	}
	request := func(id, method string, params any) {
		t.Helper()
		screen.send(t, id, method, params)
		if init, ok := params.(p.InitializeParams); ok {
			init.Credential = "test-credential"
			params = init
		}
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		record("to_engine", p.Message{ID: id, Method: method, Params: raw})
		response := screen.recv(t)
		if response.ID != id {
			t.Fatalf("expected response %s, got %+v", id, response)
		}
		record("to_screen", response)
	}
	request("init", "session/initialize", p.InitializeParams{Protocol: p.Version, Client: p.ClientInfo{Name: "Biv", Version: "1"}, Features: p.Features, Credential: f.token})
	request("cut", "session/attach", p.AttachParams{})
	run := core.Run{ID: id, SessionID: "guide", SessionIndex: 2, CreatedAt: now, UpdatedAt: now, State: core.Running,
		Request: core.Request{Workspace: "/work/guide", Loop: core.LoopRequest{Version: 1, Reads: 2}}}
	events := scenario(t, lang, run)
	projector := present.NewRun(lang, nil)
	for i, e := range events {
		e.RunID, e.Sequence, e.Time = run.ID, uint64(i+1), now
		if e.BrowserRead != nil {
			e.BrowserRead.Result.Complete = true
		}
		changes := projector.Apply(e)
		for _, c := range changes {
			var d p.Display
			switch {
			case c.Turn != nil:
				d = c.Turn.Display
			case c.Item != nil:
				d = c.Item.Display
			case c.Approval != nil:
				d = c.Approval.Display
			case c.Question != nil:
				d = c.Question.Display
			default:
				continue
			}
			if err := present.CheckDisplay(d); err != nil {
				t.Fatal(e.Kind, err)
			}
			if err := present.CheckDisplayWidth(d); err != nil {
				t.Fatal(e.Kind, err)
			}
		}
		v.mu.Lock()
		before := v.head
		err := v.applyLocked(e, changes, true)
		n := v.head - before
		v.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		for range n {
			record("to_screen", screen.recv(t))
		}
	}
	trace.WriteString("{\"conn\":\"a\",\"event\":\"disconnect\"}\n")
	return trace.Bytes()
}

func TestRecordedExtensionLoop(t *testing.T) {
	recordLoop(t, "loop-ext", "turn-extensions", func(t *testing.T, lang present.Lang, run core.Run) []core.Event {
		end := run
		end.State = core.Completed
		n := p.ExtensionNotice{Event: "trust_asked", Name: run.Request.Workspace, PromptKind: "project", CallID: "trust-guide"}
		spec := present.TrustQuestion(present.English, n)
		digest, err := decisions.QuestionDigest(run.ID, n.CallID, spec, nil)
		if err != nil {
			t.Fatal(err)
		}
		question := core.QuestionRequest{ID: "question-guide", ToolCallID: n.CallID, Spec: spec, SHA256: digest}
		answer := core.QuestionAnswer{RequestID: "answer-guide", QuestionID: question.ID, RequestedSequence: 4, SHA256: digest, Choices: []string{"allow"}}
		notice := func(n p.ExtensionNotice) core.Event { return core.Event{Kind: "ext_notice", Extension: &n} }
		answered := n
		answered.Event = "trust_answered"
		call := provider.ToolCall{ID: "list", Name: "mcp__calendar__list", Arguments: json.RawMessage(`{}`)}
		start := p.ExtensionNotice{Event: "call_started", Name: "calendar", Tool: "list", CallID: call.ID}
		done := start
		done.Event = "call_finished"
		blocked := provider.ToolCall{ID: "remove", Name: "mcp__calendar__remove", Arguments: json.RawMessage(`{}`)}
		reason := "Keep existing calendar entries."
		if lang == present.Korean {
			reason = "기존 일정은 지우지 않아요."
		}
		return []core.Event{{Kind: "state", Run: &run}, notice(p.ExtensionNotice{Event: "project_off", Name: run.Request.Workspace, PromptKind: "project"}), notice(n),
			{Kind: "question_requested", Question: &question, Extension: &n}, {Kind: "question_answered", Answer: &answer}, notice(answered),
			{Kind: "tool_started", ToolCall: &call}, notice(start), notice(done), {Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: call.ID, Content: "[]"}},
			{Kind: "tool_started", ToolCall: &blocked}, {Kind: "ext_notice", Extension: &p.ExtensionNotice{Event: "hook_blocked", Hook: "PreToolUse", Tool: blocked.Name, CallID: blocked.ID}, Text: reason},
			{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: blocked.ID, IsError: true, Content: reason}}, {Kind: "state", Run: &end}}
	})
}

func TestTracedPrivateLoop(t *testing.T) {
	for _, lang := range []present.Lang{present.English, present.Korean} {
		t.Run(string(lang), func(t *testing.T) {
			trace := traceLoop(t, lang, "turn-key", func(t *testing.T, _ present.Lang, run core.Run) []core.Event {
				end := run
				end.State = core.Completed
				private := &p.PrivateAsk{For: p.PrivateServiceKey, Where: "notes.example"}
				spec := core.QuestionSpec{Title: "Key for notes.example", Prompt: "Reading your notes needs this service's key."}
				digest, err := decisions.QuestionDigest(run.ID, "key-a", spec, private)
				if err != nil {
					t.Fatal(err)
				}
				q := core.QuestionRequest{ID: "question-key", ToolCallID: "key-a", Spec: spec, SHA256: digest, Private: private}
				a := core.QuestionAnswer{RequestID: "answer-key", QuestionID: q.ID, RequestedSequence: 2, SHA256: digest, Given: true}
				return []core.Event{{Kind: "state", Run: &run}, {Kind: "question_requested", Question: &q}, {Kind: "question_answered", Answer: &a}, {Kind: "state", Run: &end}}
			})
			if !bytes.Contains(trace, []byte(`"private":{"for":"service_key","where":"notes.example"}`)) || !bytes.Contains(trace, []byte(`"answer":{"given":true}`)) {
				t.Fatalf("the card is not marked private or its answer not only given:\n%s", trace)
			}
			if bytes.Contains(trace, []byte(`"private":"`)) || bytes.Contains(trace, []byte(`"question/answer"`)) {
				t.Fatal("a frame has a field that could hold the value")
			}
		})
	}
}
