package present

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func TestLoopPlanNamesTheStagesItSkipped(t *testing.T) {
	steps := []struct {
		event          core.Event
		stage, skipped string
	}{
		{loopStart(), "", ""},
		{core.Event{Kind: "brief", Brief: &looprules.Brief{Goal: "A page"}}, "research", ""},
		{core.Event{Kind: "todo", Todo: []looprules.Todo{{ID: "a", Title: "Build", Status: looprules.Doing}}}, "plan", "research"},
		{core.Event{Kind: "tool_call_preview", ToolPreview: &core.ToolPreview{CallID: "w", Name: "write_file", Arguments: []byte(`{"path":"a.html","content":"x"}`)}}, "build", "research"},
		{core.Event{Kind: "research_read", ResearchRead: &core.ResearchRead{URLs: []string{"https://docs.example/a"}}}, "build", ""},
		{core.Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "Done."}}, "result", "check"},
	}
	var events []core.Event
	for _, s := range steps {
		events = append(events, s.event)
	}
	events = journal(events...)
	p := NewRun(English, nil)
	for n, e := range events {
		changes := p.Apply(e)
		if got := strings.Join(p.loop.plan.Skipped, ","); p.loop.plan.Stage != steps[n].stage || got != steps[n].skipped {
			t.Fatalf("after event %d (%s): stage %q skipped %q, want %q and %q", n+1, e.Kind, p.loop.plan.Stage, got, steps[n].stage, steps[n].skipped)
		}
		for _, c := range changes {
			if c.Item != nil && c.Item.Kind == protocol.ItemPlan && strings.Join(c.Item.Detail.Plan.Skipped, ",") != steps[n].skipped {
				t.Fatalf("after event %d: the plan item says %q was skipped, the work says %q", n+1, c.Item.Detail.Plan.Skipped, steps[n].skipped)
			}
		}
	}
	if shown := p.turn.Items[p.loop.index].Detail.Plan; shown.Stage != "result" || strings.Join(shown.Skipped, ",") != "check" {
		t.Fatalf("final plan: %+v", shown)
	}
}

func TestTurnReportsOnlyWhenSomethingChangedOrWasChecked(t *testing.T) {
	done := core.Event{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{}}
	scaffolded := core.Event{Kind: "turn_range", TurnRange: &core.TurnRange{Files: []string{"app/package.json"}, Commits: 1}}
	turn, _ := checked(t, English, journal(loopStart(), scaffolded, done))
	if n := len(turn.Items); n == 0 || turn.Items[n-1].Kind != protocol.ItemEvidence || !slices.Equal(turn.Items[n-1].Detail.Evidence.Files, []string{"app/package.json"}) {
		t.Fatalf("files a command made end without a report: %+v", turn.Items)
	}
	talk, _ := checked(t, English, journal(loopStart(), done))
	if slices.ContainsFunc(talk.Items, func(i protocol.Item) bool { return i.Kind == protocol.ItemEvidence }) {
		t.Fatalf("an answer that changed nothing ends with a report: %+v", talk.Items)
	}
}

func TestRecheckFoldsTheAnswerUntilANewOneReplacesIt(t *testing.T) {
	answer := func(text string) core.Event {
		return core.Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: text}}
	}
	verdict := func(repair bool) core.Event {
		return core.Event{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{Repair: repair}}
	}
	replies := func(turn protocol.Turn) []protocol.Item {
		return slices.DeleteFunc(slices.Clone(turn.Items), func(i protocol.Item) bool { return i.Kind != protocol.ItemMessage })
	}
	events := journal(loopStart(), answer("First."), verdict(true), answer("Second."), verdict(false), state(core.Completed))
	p := NewRun(English, nil)
	for n, e := range events {
		p.Apply(e)
		if n == 2 {
			if first := replies(p.turn)[0]; first.State != protocol.ItemRunning || !first.Superseded || first.Display != en[replyFolded] {
				t.Fatalf("while Biv checks again the first answer is not folded: %+v", first)
			}
		}
	}
	turn, _ := checked(t, English, events)
	if got := replies(turn); len(got) != 2 || !got[0].Superseded || got[0].State != protocol.ItemCompleted ||
		got[1].Superseded || got[1].State != protocol.ItemCompleted || got[1].Text != "Second." || got[1].Display != en[reply] {
		t.Fatalf("the new answer did not replace the first: %+v", got)
	}
	stopped, _ := checked(t, English, journal(loopStart(), answer("Only."), verdict(true), state(core.Cancelled)))
	if got := replies(stopped); len(got) != 1 || got[0].Superseded || got[0].State != protocol.ItemCompleted || got[0].Display != en[reply] {
		t.Fatalf("the only answer was lost: %+v", got)
	}
}

func TestChecksSayWhatTheyChecked(t *testing.T) {
	call := func(id, name, args string) []core.Event {
		return []core.Event{
			{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: id, Name: name, Arguments: []byte(args)}},
			{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: id, Content: `{}`}},
		}
	}
	run := `{"argv":["python3","-c","print(1)"]}`
	events := []core.Event{loopStart()}
	events = append(events, call("before", "run_command", run)...)
	events = append(events, core.Event{Kind: "file_write_finished", File: &core.FileWriteEvidence{Path: "site/a.html", Outcome: "applied"}})
	events = append(events, call("run", "run_command", run)...)
	events = append(events, call("read", "read_file", `{"path":"site/a.html"}`)...)
	turn, _ := checked(t, Korean, journal(append(events, state(core.Completed))...))
	var got []string
	for _, i := range turn.Items {
		if i.Detail != nil && i.Detail.Tool != "" {
			got = append(got, i.Display.Done)
		}
	}
	if want := []string{"python3 실행 완료", ko[worksChecked].Done, "a.html 확인 완료"}; !slices.Equal(got, want) {
		t.Fatalf("steps %q, want %q", got, want)
	}
}

func TestResultCardOpensTheNewestResult(t *testing.T) {
	step := func(id, path string) []core.Event {
		tool, name := "write_file", path
		if rest, ok := strings.CutPrefix(path, "read "); ok {
			tool, name = "read_file", rest
		}
		events := []core.Event{{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: id, Name: tool, Arguments: []byte(`{"path":"` + name + `","content":"x"}`)}}}
		if tool == "write_file" {
			events = append(events, core.Event{Kind: "file_write_finished", File: &core.FileWriteEvidence{ToolCallID: id, Path: name, Outcome: "applied"}})
		}
		return append(events, core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: id, Content: `{}`}})
	}
	opens := map[string]string{"shot.png": "image", "index.html": "page"}
	run := func(paths ...string) []protocol.Item {
		t.Helper()
		events := []core.Event{loopStart()}
		for n, path := range paths {
			events = append(events, step(fmt.Sprint("s", n), path)...)
		}
		events = append(events, core.Event{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{}}, state(core.Completed))
		p := NewRun(English, nil)
		p.Preview = func(i protocol.Item, receipt core.Event) string {
			if receipt.File != nil {
				return opens[receipt.File.Path]
			}
			if i.Detail != nil && len(i.Detail.Paths) == 1 {
				return opens[i.Detail.Paths[0]]
			}
			return ""
		}
		for _, e := range journal(events...) {
			p.Apply(e)
		}
		return p.turn.Items
	}
	card := func(paths ...string) *protocol.ItemOpen {
		t.Helper()
		items := run(paths...)
		for _, i := range items {
			if i.Kind == protocol.ItemEvidence {
				return i.Open
			}
		}
		t.Fatalf("%v made no result card: %+v", paths, items)
		return nil
	}
	if got := card("shot.png", "index.html", "style.css"); got == nil || got.Kind != "page" {
		t.Fatalf("the card does not open the newest result: %+v", got)
	}
	if got := card("index.html", "shot.png"); got == nil || got.Kind != "image" {
		t.Fatalf("the card does not open the newest result: %+v", got)
	}
	if got := card("style.css"); got != nil {
		t.Fatalf("a card with nothing to open offers %+v", got)
	}
	if got := card("index.html", "read shot.png"); got == nil || got.Kind != "page" {
		t.Fatalf("a file Biv only read became the turn's result: %+v", got)
	}
	read := false
	for _, i := range run("index.html", "read shot.png") {
		if i.Detail != nil && i.Detail.Tool == "read_file" {
			read = i.Open != nil && i.Open.Kind == "image"
		}
	}
	if !read {
		t.Fatal("the read step itself should still open")
	}
}

func TestCardSaysBivTriedItOnItsOwn(t *testing.T) {
	run := []core.Event{
		{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: "run", Name: "run_command", Arguments: []byte(`{"argv":["python3","-c","print(1)"]}`)}},
		{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: "run", Content: `{"exit_code":0}`}},
	}
	write := core.Event{Kind: "file_write_finished", File: &core.FileWriteEvidence{Path: "site/a.html", Outcome: "applied"}}
	card := func(events ...core.Event) string {
		events = append(append([]core.Event{loopStart()}, events...),
			core.Event{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{}}, state(core.Completed))
		turn, _ := checked(t, Korean, journal(events...))
		for _, i := range turn.Items {
			if i.Kind == protocol.ItemEvidence && len(i.Detail.Evidence.Lines) > 0 {
				return i.Detail.Evidence.Lines[0].Text
			}
		}
		return ""
	}
	if got, want := card(append([]core.Event{write}, run...)...), prose(ko[triedOwn].Title, ko[triedOwn].Next); got != want {
		t.Fatalf("after Biv's own passing test the card says %q, want %q", got, want)
	}
	if got, want := card(append(append([]core.Event{write}, run...), write)...), prose(ko[noChecks].Title, ko[noChecks].Next); got != want {
		t.Fatalf("after a later change the card says %q, want %q", got, want)
	}
}
