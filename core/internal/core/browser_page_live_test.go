//go:build browser_live

package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestABrowserScreenshotReachesTheNextModelCallAsAnImage(t *testing.T) {
	executable := os.Getenv("BIV_CORE_TEST_CHROMIUM")
	if executable == "" {
		t.Fatal("BIV_CORE_TEST_CHROMIUM must select the actual test browser")
	}
	input := request(t)
	input.Mode, input.MaxTurns = "plan", 2
	input.Browser = &browser.Policy{Caller: "fixture", Modes: []string{"local"}, MaxReads: 2, Priority: "background"}
	const html = `<!doctype html><html><head><title>Preview</title><style>body{margin:0;background:#fff}
@media (prefers-color-scheme: dark){body{background:#000;color:#fff}}</style></head><body><h1>Local preview</h1><button>Go</button></body></html>`
	if err := os.WriteFile(filepath.Join(input.Workspace, "preview.html"), []byte(html), 0600); err != nil {
		t.Fatal(err)
	}
	var seen *provider.Message
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if len(in.Messages) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "open", Name: "browser_open", Arguments: json.RawMessage(`{"path":"preview.html","size":"mobile","theme":"dark"}`)},
				{ID: "tree", Name: "browser_snapshot", Arguments: json.RawMessage(`{"interactive":true}`)},
				{ID: "shot", Name: "browser_screenshot", Arguments: json.RawMessage(`{"kind":"viewport"}`)},
			}}, nil
		}
		for i := range in.Messages {
			message := in.Messages[i]
			if message.Role != provider.ToolRole {
				continue
			}
			if message.IsError {
				return provider.Turn{}, fmt.Errorf("browser tool %s failed: %s", message.ToolCallID, message.Content)
			}
			if message.ToolCallID == "tree" && !strings.Contains(message.Content, `button \"Go\" [ref=s1e1]`) {
				return provider.Turn{}, fmt.Errorf("snapshot result %s", message.Content)
			}
			if message.ToolCallID == "shot" {
				seen = &message
			}
		}
		if seen == nil || len(seen.ResultImages) != 1 || in.ImageData[seen.ResultImages[0].ID] == nil {
			return provider.Turn{}, fmt.Errorf("the screenshot did not reach the model call: %+v", seen)
		}
		return provider.Turn{Text: "Saw the preview."}, nil
	}})
	if err := engine.Browser.Configure(browser.Config{Executable: executable}); err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("run %+v", final)
	}
	event := runEvent(t, engine, run.ID, func(e core.Event) bool {
		return e.BrowserAction != nil && e.BrowserAction.Screenshot != nil
	})
	shot := event.BrowserAction.Screenshot
	ref, data, err := engine.Images.Get(t.Context(), shot.Image.ID)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != shot.SHA256 || ref.Width != 780 || ref.Height != 1688 ||
		shot.View.Width != 390 || shot.View.Theme != "dark" || shot.Kind != "viewport" || event.BrowserAction.Caller != "fixture" ||
		seen.ResultImages[0].ID != shot.Image.ID {
		t.Fatalf("screenshot record %+v image %+v: %v", shot, ref, err)
	}
	owned, err := engine.Images.Owns(t.Context(), input.Workspace, shot.Image.ID)
	if err != nil || !owned {
		t.Fatalf("the screenshot is not owned by the run's workspace: %v", err)
	}
	open := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.BrowserAction != nil && e.BrowserAction.Action == "open" })
	if open.BrowserAction.Page == nil || open.BrowserAction.Page.Mode != "local" || open.BrowserAction.Path != "preview.html" ||
		open.BrowserAction.InputSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(html))) {
		t.Fatalf("open record %+v", open.BrowserAction)
	}
}
