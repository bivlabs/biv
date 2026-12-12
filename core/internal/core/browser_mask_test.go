package core

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestBrowserMaskPolicy(t *testing.T) {
	q := Request{Browser: &browser.Policy{Modes: []string{"fresh"}}}
	if maskRun(q) {
		t.Fatal("legacy run masked")
	}
	q.Loop.Version = 1
	if !maskRun(q) {
		t.Fatal("attended public page not masked")
	}
	q.Unattended = true
	if maskRun(q) {
		t.Fatal("unattended run masked")
	}
	q.Unattended, q.AgentClient = false, true
	if maskRun(q) {
		t.Fatal("agent client masked")
	}
}

func TestMaskBrowserJournalBeforeDispatch(t *testing.T) {
	j, path := indexFixture(t, nil)
	rawURL := "https://example.test/auth?q=" + strings.Repeat("private", 700) + "#private"
	open := provider.ToolCall{ID: "open", Name: "browser_open", Arguments: json.RawMessage(`{"url":"` + rawURL + `"}`)}
	act := provider.ToolCall{ID: "act", Name: "browser_act", Arguments: json.RawMessage(`{"action":"select","ref":"s1e4","value":"private"}`)}
	message := provider.Message{Role: provider.Assistant, ToolCalls: []provider.ToolCall{open, act},
		Native: &provider.NativeState{Blocks: []json.RawMessage{act.Arguments}}}
	progress := newProgressStream(j)
	progress.maskBrowser = true
	for _, c := range []provider.ToolCall{act, open} {
		if err := progress.report(provider.Progress{Kind: provider.ProgressToolCall, CallID: c.ID, Name: c.Name, Text: string(c.Arguments)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := progress.flushBrowserActs(message.ToolCalls, false, false, false); err != nil {
		t.Fatal(err)
	}
	maskBrowserMessage(&message, false, false)
	if err := j.append(Event{Kind: "message", Message: &message}); err != nil {
		t.Fatal(err)
	}
	for _, call := range message.ToolCalls {
		if err := j.append(Event{Kind: "tool_started", ToolCall: &call}); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte("private")) || !bytes.Contains(data, []byte("[hidden]")) ||
		!bytes.Contains(data, []byte("https://example.test/auth")) || !strings.Contains(string(open.Arguments), rawURL) {
		t.Fatalf("journal redaction or dispatch arguments incorrect: %v", err)
	}
	dev := provider.ToolCall{Name: "browser_open", Arguments: json.RawMessage(`{"url":"http://localhost:1234?q=keep#hash"}`)}
	msg := provider.Message{ToolCalls: []provider.ToolCall{dev, act}}
	maskBrowserMessage(&msg, false, false)
	if !bytes.Equal(msg.ToolCalls[0].Arguments, dev.Arguments) || !bytes.Equal(msg.ToolCalls[1].Arguments, act.Arguments) {
		t.Fatal("dev page journal arguments changed")
	}
}
