package present

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestKeyboardCheckKindReachesTheDetails(t *testing.T) {
	for _, loop := range []bool{true, false} {
		for _, lang := range []Lang{English, Korean} {
			r := NewRun(lang, nil)
			start := state(core.Running)
			if loop {
				start = loopStart()
			}
			r.Apply(start)
			for n, tc := range []struct {
				args  string
				act   *core.BrowserActRecord
				kind  string
				done  string
				check string
			}{
				{`{"action":"keyboard","ref":"s1e2"}`, &core.BrowserActRecord{Action: "keyboard", Keyboard: &browser.KeyboardResult{Pass: true}},
					"keyboard", strings.Replace(r.words[namedKeyboard].Done, "#1", "Send", 1), `{"kind":"keyboard"}`},
				{`{"action":"keyboard","ref":"s1e2","key":"Space"}`, &core.BrowserActRecord{Action: "keyboard", Keyboard: &browser.KeyboardResult{Reached: true}},
					"keyboard", r.words[keyboardMissed].Done, `{"kind":"keyboard","missed":true}`},
				{`{"action":"click","ref":"s1e2"}`, &core.BrowserActRecord{Action: "click"}, "", strings.Replace(r.words[buttonClick].Done, "#1", "Send", 1), `{}`},
			} {
				id := string(rune('a' + n))
				call := provider.ToolCall{ID: id, Name: "browser_act", Arguments: []byte(tc.args)}
				changes := r.Apply(core.Event{Kind: "tool_started", ToolCall: &call, Sequence: uint64(n + 2)})
				before := changes[len(changes)-1].Item
				r.Apply(core.Event{Kind: "browser_action", BrowserAction: &core.BrowserAction{ToolCallID: id,
					Target: &browser.Target{Role: "button", Name: "Send"}, Act: tc.act}})
				changes = r.Apply(core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: id, Content: "{}"}})
				after := changes[len(changes)-1].Item
				if !loop {
					if before.Detail.Check != nil || after.Detail.Check != nil {
						t.Fatalf("non-loop projection changed: %+v", after.Detail.Check)
					}
					continue
				}
				if before.Detail.Check == nil || before.Detail.Check.Kind != tc.kind || after.Detail.Check == nil ||
					after.Detail.Check.Kind != tc.kind || after.Display.Done != tc.done {
					t.Fatalf("%s: %+v -> %+v %+v", tc.args, before.Detail.Check, after.Detail.Check, after.Display)
				}
				running, _ := json.Marshal(before.Detail.Check)
				finished, _ := json.Marshal(after.Detail.Check)
				if string(running) != strings.Replace(tc.check, `,"missed":true`, "", 1) || string(finished) != tc.check {
					t.Fatalf("%s: check bytes %s -> %s, want %s", tc.args, running, finished, tc.check)
				}
			}
		}
	}
}

func TestKeyboardGapsReachTheEvidence(t *testing.T) {
	gaps := []looprules.Gap{{Code: "keyboard_fail", Detail: "Send"}, {Code: "keyboard_unchecked", Detail: "Save"}}
	for _, lang := range []Lang{English, Korean} {
		words := NewRun(lang, nil).words
		verdict := &looprules.CompletionVerdict{Gaps: gaps, KeyboardPassed: []string{"Open"}}
		turn, _ := checked(t, lang, journal(loopStart(), core.Event{Kind: "completion_verdict", CompletionVerdict: verdict}))
		d := turn.Items[len(turn.Items)-1].Detail.Evidence
		want := []p.EvidenceLine{{Text: words[keyboardPassed].Title + ": Open", Mark: "checked"},
			{Text: words[keyboardFailed].Title + ": Send", Mark: "failed"},
			{Text: words[keyboardUntried].Title + ": Save", Mark: "unchecked"}}
		if !slices.Equal(d.Lines, want) || len(d.Gaps) != 0 {
			t.Fatalf("lines %+v gaps %+v", d.Lines, d.Gaps)
		}
	}
}
