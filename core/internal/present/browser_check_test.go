package present

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestBrowserCheckFacts(t *testing.T) {
	for _, loop := range []bool{false, true} {
		r := NewRun(Korean, nil)
		start := state(core.Running)
		if loop {
			start = loopStart()
		}
		r.Apply(start)
		file := func(outcome string) {
			r.Apply(core.Event{Kind: "file_write_finished", File: &core.FileWriteEvidence{Path: "index.html", Outcome: outcome}})
		}
		file("applied")
		for n, tc := range []struct {
			tool, args, size string
			again            bool
			errors           *int
		}{
			{"snapshot", `{}`, "", false, nil}, {"open", `{"size":"desktop"}`, "desktop", false, nil},
			{"read", `{}`, "desktop", false, nil}, {"act", `{"action":"type","text":"secret"}`, "desktop", false, nil},
			{"screenshot", `{"size":"mobile"}`, "mobile", false, nil}, {"layout", `{}`, "mobile", false, nil},
			{"motion", `{}`, "mobile", false, nil}, {"baseline", `{}`, "mobile", false, nil}, {"contrast", `{}`, "mobile", false, nil},
			{"console", `{}`, "mobile", false, new(2)}, {"open", `{}`, "", true, nil}, {"console", `{}`, "", true, new(0)},
		} {
			id := fmt.Sprint(n)
			call := provider.ToolCall{ID: id, Name: "browser_" + tc.tool, Arguments: []byte(tc.args)}
			changes := r.Apply(core.Event{Kind: "tool_started", ToolCall: &call, Sequence: uint64(n + 1)})
			before := changes[len(changes)-1].Item
			rec := core.BrowserAction{ToolCallID: id}
			name := "저장할 이름을 적어 주세요"
			if tc.tool == "act" {
				rec.Target = &browser.Target{Role: "textbox", Name: name}
			}
			if tc.errors != nil {
				rec.Console = &core.BrowserConsoleRecord{Errors: *tc.errors}
			}
			r.Apply(core.Event{Kind: "browser_action", BrowserAction: &rec})
			changes = r.Apply(core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: id, Content: "{}"}})
			after := changes[len(changes)-1].Item
			if loop {
				want := p.CheckDetail{Size: tc.size, Again: tc.again}
				if !reflect.DeepEqual(before.Detail.Check, &want) {
					t.Fatalf("%s start: %+v, want %+v", tc.tool, before.Detail.Check, want)
				}
				want.Errors = tc.errors
				if !reflect.DeepEqual(after.Detail.Check, &want) || after.Display.Doing == "" || after.Display.Done == "" {
					t.Fatalf("%s finish: %+v %+v", tc.tool, after.Detail.Check, after.Display)
				}
				if tc.tool == "act" {
					clipped := clipCells(name, 14)
					if strings.Contains(before.Display.Doing, clipped) || !strings.Contains(after.Display.Doing, clipped) || !strings.Contains(after.Display.Done, clipped) || strings.Contains(fmt.Sprint(before.Display, after.Display), "secret") {
						t.Fatalf("action target: %+v -> %+v", before.Display, after.Display)
					}
				}
			} else if before.Detail.Check != nil || after.Detail.Check != nil || after.Display.Doing != "" {
				t.Fatalf("non-loop browser projection changed: %+v -> %+v", before, after)
			}
			if n == 2 {
				file("refused")
			}
			if tc.errors != nil {
				file("applied")
			}
		}
	}
}
