//go:build browser_live && research_live

package core_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func finished(t *testing.T, engine *core.Engine, input core.Request) []core.Event {
	t.Helper()
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	for {
		current, events, changed, err := engine.Snapshot(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		if current.State != core.Running {
			if current.State != core.Completed {
				t.Fatalf("the live read did not complete: %+v", current)
			}
			if out := os.Getenv("BIV_CORE_LIVE_EVENTS"); out != "" {
				var lines []byte
				for _, event := range events {
					data, err := json.Marshal(event)
					if err != nil {
						t.Fatal(err)
					}
					lines = append(append(lines, data...), '\n')
				}
				if err := os.WriteFile(out, lines, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			return events
		}
		select {
		case <-changed:
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
}

func oneCall(call provider.ToolCall) backend {
	return backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
		if len(input.Messages) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{call}}, nil
		}
		return provider.Turn{Text: "Read the paper."}, nil
	}}
}

func TestReadPageReadsAPDFChromiumCannotShow(t *testing.T) {
	engine := budgetEngine(t, oneCall(provider.ToolCall{ID: "paper", Name: "read_page",
		Arguments: json.RawMessage(`{"url":"https://arxiv.org/pdf/1706.03762","mode":"fresh","pages":"1","images":true}`)}))
	executable := os.Getenv("BIV_CORE_TEST_CHROMIUM")
	if executable == "" {
		t.Fatal("BIV_CORE_TEST_CHROMIUM must explicitly select the test browser")
	}
	if err := engine.Browser.Configure(browser.Config{Executable: executable}); err != nil {
		t.Fatal(err)
	}
	input := request(t)
	input.Mode, input.Timeout = "plan", 120
	input.Browser = &browser.Policy{Caller: "plan", Modes: []string{"fresh"}, MaxReads: 2, Priority: "interactive"}
	browserReads, sourceRead, answered := 0, false, false
	for _, event := range finished(t, engine, input) {
		if event.BrowserRead != nil {
			browserReads++
		}
		if read := event.SourceRead; read != nil {
			sourceRead = read.Error == "" && read.Result.Complete && strings.HasPrefix(read.Result.Text, "PDF, 15 pages. Page 1 follows.") &&
				strings.Contains(read.Result.Text, "Attention Is All You Need")
		}
		if message := event.Message; message != nil && message.Role == provider.ToolRole && message.ToolCallID == "paper" {
			answered = !message.IsError && strings.Contains(message.Content, "Attention Is All You Need") && len(message.ResultImages) == 1
		}
	}
	if browserReads != 1 || !sourceRead || !answered {
		t.Fatalf("PDF read through read_page: browser reads %d, source read %t, answered %t", browserReads, sourceRead, answered)
	}
}

func TestReadSourceReadsAPDFResponse(t *testing.T) {
	engine := budgetEngine(t, oneCall(provider.ToolCall{ID: "paper", Name: "read_source",
		Arguments: json.RawMessage(`{"url":"https://arxiv.org/pdf/1706.03762","pages":"2"}`)}))
	input := request(t)
	input.Mode, input.Research, input.Timeout = "plan", true, 60
	read := false
	for _, event := range finished(t, engine, input) {
		if source := event.SourceRead; source != nil {
			read = source.Error == "" && source.Result.Complete && source.Result.ContentType == "application/pdf" &&
				strings.HasPrefix(source.Result.Text, "PDF, 15 pages. Page 2 follows.")
		}
	}
	if !read {
		t.Fatal("read_source did not read page 2 of the PDF response")
	}
}
