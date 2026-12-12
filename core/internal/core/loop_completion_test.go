package core_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestLoopCompletionAtModelBoundary(t *testing.T) {
	const claim = "All tests pass."
	const clean = "I have not run the tests."
	reply := func(text string) provider.Turn {
		return provider.Turn{Text: text, WorkDisposition: &provider.WorkDisposition{Kind: "completed", SummaryQuote: text,
			Remaining: []provider.WorkRemaining{}, Decisions: []provider.WorkDecision{}, Evidence: []provider.WorkEvidence{}}}
	}
	todo := toolCall(t, "list", "set_todo", map[string]any{"items": []map[string]string{
		{"id": "publish", "title": "Publish", "status": "pending"}}})
	brief := toolCall(t, "brief", "set_brief", map[string]any{"kind": "change", "scale": "small_change", "goal": "Edit the page", "for_whom": "owner",
		"done_when": []string{"page updated"}, "files_estimate": 1, "plan_page": "Edit and check."})
	write := toolCall(t, "page", "write_file", map[string]string{"path": "page.tsx", "content": "page"})
	check := toolCall(t, "check", "run_command", map[string]any{"argv": []string{fakeTool(t, "go"), "test"}})
	calls := func(tools ...provider.ToolCall) provider.Turn { return provider.Turn{ToolCalls: tools} }
	for _, tc := range []struct {
		name      string
		turns     []provider.Turn
		repairs   int
		feedback  string
		finalGaps []string
		browser   bool
		maxTurns  int
	}{
		{name: "clean", turns: []provider.Turn{reply(clean)}},
		{name: "corrected claim", turns: []provider.Turn{reply(claim), reply(clean)}, repairs: 1, feedback: "no test command passed"},
		{name: "repair by running check", turns: []provider.Turn{calls(brief, write), reply("Done."), calls(check), reply(claim)},
			repairs: 1, feedback: "last file change"},
		{name: "exhausted", turns: []provider.Turn{reply(claim), reply(claim), reply(claim)}, repairs: 2,
			feedback: "no test command passed", finalGaps: []string{"audit_finding"}},
		{name: "open todo", turns: []provider.Turn{calls(todo), reply("Done."), reply("Done."), reply("Done.")}, repairs: 2,
			feedback: "publish", finalGaps: []string{"open_todo"}},
		{name: "screen needs a look even after tests", turns: []provider.Turn{calls(brief, write, check), reply(claim), reply(claim), reply(claim)},
			browser: true, repairs: 2, feedback: "page.tsx", finalGaps: []string{"missing_rendered_look"}},
		{name: "new write invalidates passing check", turns: []provider.Turn{calls(brief, check, write), reply(claim)},
			maxTurns: 2, feedback: "last file change", finalGaps: []string{"missing_check"}},
		{name: "passing check without browser", turns: []provider.Turn{calls(brief, write, check), reply(claim)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := existingBriefRequest(t)
			r.AllowExec, r.AllowWrite, r.MaxTurns = true, true, tc.maxTurns
			r.WorkDisposition.Version, r.Loop.Version = 1, 1
			r.Unattended = true
			if tc.browser {
				r.Browser = &browser.Policy{Caller: "fixture", Modes: []string{"local"}, Priority: "interactive", MaxReads: 2}
			}
			var n int
			var received []string
			e := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				if n == len(tc.turns) {
					return provider.Turn{}, fmt.Errorf("unexpected extra model call")
				}
				last := in.Messages[len(in.Messages)-1]
				if n > 0 && len(tc.turns[n-1].ToolCalls) == 0 {
					if last.Role != provider.User || !strings.Contains(last.Content, tc.feedback) {
						return provider.Turn{}, fmt.Errorf("missing repair feedback: %+v", last)
					}
					received = append(received, last.Content)
				}
				n++
				return tc.turns[n-1], nil
			}})
			if tc.browser {
				if err := e.Browser.Configure(browser.Config{Executable: fakeTool(t, "browser")}); err != nil {
					t.Fatal(err)
				}
			}
			run := offerRun(t, e, r)
			if run.State != core.Completed || n != len(tc.turns) {
				t.Fatalf("state=%s calls=%d error=%s", run.State, n, run.Error)
			}
			var repairs, gaps []string
			var lastReply string
			var verdicts int
			var result *core.WorkDisposition
			for _, ev := range runEvents(t, e, run.ID) {
				if ev.Kind == "message" && ev.Message.Role == provider.Assistant {
					lastReply = ev.Message.Content
				}
				if ev.Audit != nil {
					result = ev.Audit.WorkDisposition
				}
				if v := ev.CompletionVerdict; v != nil {
					verdicts++
					if v.Repair {
						if ev.Message == nil || ev.Owner != nil {
							t.Fatalf("repair missing a durable engine message: %+v", ev)
						}
						repairs = append(repairs, ev.Message.Content)
					} else {
						for _, gap := range v.Gaps {
							gaps = append(gaps, gap.Code)
						}
					}
				}
			}
			if verdicts != tc.repairs+1 || len(repairs) != tc.repairs || !slices.Equal(repairs, received) || !slices.Equal(gaps, tc.finalGaps) {
				t.Fatalf("verdicts=%d journal repairs=%q received=%q final gaps=%v", verdicts, repairs, received, gaps)
			}
			if len(gaps) != 0 {
				if result != nil || !strings.Contains(lastReply, tc.feedback) || lastReply == tc.turns[n-1].Text {
					t.Fatalf("unsupported terminal result: %q, %+v", lastReply, result)
				}
			} else if lastReply != tc.turns[n-1].Text || result == nil || result.Kind != "completed" {
				t.Fatalf("lost clean final answer or disposition: %q, %+v", lastReply, result)
			}
		})
	}
}
