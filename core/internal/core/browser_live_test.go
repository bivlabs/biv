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

func TestPublicBrowserResearchThroughCore(t *testing.T) {
	engine := budgetEngine(t, backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
		if len(input.Messages) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "search", Name: "search_web", Arguments: json.RawMessage(`{"query":"Go programming language official documentation"}`)},
				{ID: "source", Name: "read_page", Arguments: json.RawMessage(`{"url":"https://go.dev/doc/","mode":"fresh"}`)},
			}}, nil
		}
		return provider.Turn{Text: "The public browser attempts ended; inspect both original observations."}, nil
	}})
	executable := os.Getenv("BIV_CORE_TEST_CHROMIUM")
	if executable == "" {
		t.Fatal("BIV_CORE_TEST_CHROMIUM must explicitly select the test browser")
	}
	if err := engine.Browser.Configure(browser.Config{Executable: executable}); err != nil {
		t.Fatal(err)
	}
	input := request(t)
	input.Mode, input.Timeout = "plan", 90
	input.Browser = &browser.Policy{Caller: "plan", Modes: []string{"search", "fresh"}, MaxReads: 2, Priority: "interactive"}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	var events []core.Event
	for {
		current, observed, changed, err := engine.Snapshot(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		if current.State != core.Running {
			if current.State != core.Completed {
				t.Fatalf("browser fixture did not complete: %+v", current)
			}
			events = observed
			break
		}
		select {
		case <-changed:
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
	reads := 0
	for _, event := range events {
		if event.BrowserRead == nil {
			continue
		}
		reads++
		read := event.BrowserRead
		if read.Error != "" || read.Result.Text == "" || !read.Result.Settled {
			t.Errorf("public browser visit failed: mode=%s operation=%s url=%s error=%s title=%s",
				read.Result.Mode, read.Operation, read.Result.FinalURL, read.Error, read.Result.Title)
			continue
		}
		if read.Operation == "search" && !strings.Contains(read.Result.Text, "go.dev") {
			t.Errorf("search did not expose the expected candidate: title=%s text=%s", read.Result.Title, read.Result.Text)
		}
		if read.Operation == "read" && !strings.Contains(read.Result.Text, "Documentation") {
			t.Errorf("official documentation did not render: title=%s text=%s", read.Result.Title, read.Result.Text)
		}
		t.Logf("PUBLIC_BROWSER_OBSERVATION operation=%s url=%s bytes=%d complete=%t blocked=%d sha256=%s",
			read.Operation, read.Result.FinalURL, len(read.Result.Text), read.Result.Complete, read.Result.Blocked, read.Result.SHA256)
	}
	if reads != 2 {
		t.Fatalf("browser reads=%d", reads)
	}
}
