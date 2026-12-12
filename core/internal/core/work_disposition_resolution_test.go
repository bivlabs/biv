package core

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestWorkResolutionKeepsLaterVerifiedCheckWithoutPermanentEarlierFailure(t *testing.T) {
	for _, differentView := range []bool{false, true} {
		t.Run(fmt.Sprint(differentView), func(t *testing.T) {
			j, err := openJournal(filepath.Join(t.TempDir(), "run.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := j.close(); err != nil {
					t.Error(err)
				}
			})
			run := Run{ID: "root", State: Running, Request: Request{Workspace: t.TempDir()}}
			if err := j.append(Event{Kind: "state", Run: &run}); err != nil {
				t.Fatal(err)
			}
			runtime := runTools{engine: &Engine{}, run: run}
			for index, passed := range []bool{false, false, true, true} {
				id := fmt.Sprintf("layout-%d", index)
				call := provider.ToolCall{ID: id, Name: "browser_layout", Arguments: []byte(`{"scope":"main"}`)}
				if err := j.append(Event{Kind: "tool_started", ToolCall: &call}); err != nil {
					t.Fatal(err)
				}
				view := browser.View{Size: "desktop", Width: 1280, Height: 800, Scale: 1}
				if differentView && passed {
					view.Width = 1920
				}
				report := browser.LayoutReport{URL: "https://example.test/", View: view, Checked: 1, Pass: passed}
				action := BrowserAction{ToolCallID: id, Caller: "fixture", Action: "layout", URL: "https://example.test/",
					Arguments: call.Arguments, Layout: &BrowserCheckRecord{Checked: 1, Pass: passed, SHA256: digest(report)}}
				content, err := runtime.recordAction(j, &action, time.Now(), report, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				if err := j.append(Event{Kind: "message", Message: &provider.Message{
					Role: provider.ToolRole, ToolCallID: id, Content: content}}); err != nil {
					t.Fatal(err)
				}
			}
			_, events, _, err := j.snapshot(0)
			if err != nil {
				t.Fatal(err)
			}
			resolution := workResolution{check: WorkResolutionCheck{Blockers: []WorkResolutionBlock{}, Repairs: []WorkRepairRef{}},
				checks: map[string]Event{}}

			for _, event := range events {
				if event.BrowserAction != nil {
					resolution.browserCheck(event, events)
				}
			}

			if differentView {
				if len(resolution.check.Blockers) != 1 || resolution.check.Blockers[0].Code != "check_result_unresolved" ||
					len(resolution.check.Repairs) != 0 {
					t.Fatalf("a different viewport cleared the failed check: %+v", resolution.check)
				}
				return
			}
			if len(resolution.check.Blockers) != 0 || len(resolution.check.Repairs) != 1 ||
				resolution.check.Repairs[0].Earlier.Sequence != 6 || resolution.check.Repairs[0].Later.Sequence != 9 {
				t.Fatalf("verified recovery was hidden or repeated: %+v", resolution.check)
			}
		})
	}
}
