//go:build browser_live

package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestLocalHTMLObservationUsesSelectedBrowserAndSharedReadLimit(t *testing.T) {
	executable := os.Getenv("BIV_CORE_TEST_CHROMIUM")
	if executable == "" {
		t.Fatal("BIV_CORE_TEST_CHROMIUM must select the actual test browser")
	}
	input := request(t)
	input.Mode, input.MaxTurns = "plan", 2
	input.Browser = &browser.Policy{Caller: "fixture", Modes: []string{"local"}, MaxReads: 2, Priority: "background"}
	const html = `<!doctype html><html><head><meta charset="utf-8"><style>body{margin:0}main{width:100%;overflow-wrap:anywhere}</style></head><body><main>Original report ` + "\uc6d0\ubcf8" + `</main></body></html>`
	if err := os.WriteFile(filepath.Join(input.Workspace, "preview.html"), []byte(html), 0600); err != nil {
		t.Fatal(err)
	}
	seen := 0
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if len(in.Messages) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "narrow", Name: "observe_html", Arguments: json.RawMessage(`{"path":"preview.html","width":400,"height":900}`)},
				{ID: "wide", Name: "observe_html", Arguments: json.RawMessage(`{"path":"preview.html","width":1200,"height":900}`)},
				{ID: "over-limit", Name: "observe_html", Arguments: json.RawMessage(`{"path":"preview.html","width":800,"height":900}`)},
			}}, nil
		}
		for _, message := range in.Messages {
			if message.Role != provider.ToolRole {
				continue
			}
			if message.ToolCallID == "over-limit" {
				if !message.IsError {
					return provider.Turn{}, fmt.Errorf("local observations escaped the shared browser limit")
				}
				continue
			}
			var observed struct {
				InputSHA256 string `json:"input_sha256"`
				Result      struct {
					Mode     string `json:"mode"`
					Text     string `json:"text"`
					Complete bool   `json:"complete"`
					Layout   struct {
						Width         int `json:"width"`
						DocumentWidth int `json:"document_width"`
					} `json:"layout"`
				} `json:"result"`
			}
			wantWidth := 400
			if message.ToolCallID == "wide" {
				wantWidth = 1200
			}
			if message.IsError || json.Unmarshal([]byte(message.Content), &observed) != nil ||
				observed.InputSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(html))) ||
				observed.Result.Mode != "local" || !observed.Result.Complete ||
				observed.Result.Text != "Original report \uc6d0\ubcf8" ||
				observed.Result.Layout.Width != wantWidth || observed.Result.Layout.DocumentWidth != wantWidth {
				return provider.Turn{}, fmt.Errorf("actual local rendering differs: %s", message.Content)
			}
			seen++
		}
		return provider.Turn{Text: "Observed both requested viewports."}, nil
	}})
	if err := engine.Browser.Configure(browser.Config{Executable: executable}); err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed || seen != 2 ||
		final.Request.AllowWrite || final.Request.AllowExec {
		t.Fatalf("read-only local observation failed: seen=%d run=%+v", seen, final)
	}
	_, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range events {
		if event.BrowserRead != nil {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("actual browser receipts = %d, want 2", count)
	}
}
