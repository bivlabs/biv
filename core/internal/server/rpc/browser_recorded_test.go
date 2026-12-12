package rpc

import (
	"fmt"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestRecordedBrowserChecks(t *testing.T) {
	recordLoop(t, "loop-checks", "turn-checks", func(_ *testing.T, _ present.Lang, run core.Run) []core.Event {
		events := []core.Event{{Kind: "state", Run: &run}}
		step := func(name, args string, record core.Event) {
			id := fmt.Sprint(len(events))
			if record.BrowserAction != nil {
				record.BrowserAction.ToolCallID = id
				record.BrowserAction.Arguments = []byte(args)
			}
			if record.File != nil {
				record.File.ToolCallID = id
			}
			events = append(events, core.Event{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: id, Name: name, Arguments: []byte(args)}}, record, core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: id, Content: "{}"}})
		}
		check := func(name, args string, target *browser.Target, errors *int) {
			b := core.BrowserAction{Action: name, Target: target}
			if errors != nil {
				b.Console = &core.BrowserConsoleRecord{Errors: *errors}
			}
			step("browser_"+name, args, core.Event{Kind: "browser_action", BrowserAction: &b})
		}
		for _, name := range []string{"open", "screenshot", "open", "snapshot", "type", "button", "checkbox", "mobile", "snapshot", "link", "screenshot", "console"} {
			switch name {
			case "open":
				check(name, `{"size":"desktop","path":"index.html"}`, nil, nil)
			case "mobile":
				check("open", `{"size":"mobile","path":"index.html"}`, nil, nil)
			case "type":
				check("act", `{"action":"type","ref":"r1","text":"Book"}`, &browser.Target{Role: "textbox", Name: "Title"}, nil)
			case "button", "checkbox", "link":
				check("act", `{"action":"click","ref":"r2"}`, &browser.Target{Role: name, Name: "Details"}, nil)
			case "console":
				check(name, `{}`, nil, new(1))
			default:
				check(name, `{}`, nil, nil)
			}
		}
		step("edit_file", `{"path":"index.html","old":"red","new":"navy"}`, core.Event{Kind: "file_write_finished", File: &core.FileWriteEvidence{Path: "index.html", Outcome: "applied", After: &evidence.Entry{Size: 12900}}})
		check("open", `{"size":"desktop","path":"index.html"}`, nil, nil)
		check("screenshot", `{}`, nil, nil)
		check("console", `{}`, nil, new(0))
		end := run
		end.State = core.Completed
		return append(events, core.Event{Kind: "state", Run: &end})
	})
}
