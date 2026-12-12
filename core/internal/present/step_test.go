package present

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func TestLoopStepsSayWhatTheyTouched(t *testing.T) {
	tool := func(id, name, args string) core.Event {
		return core.Event{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: id, Name: name, Arguments: []byte(args)}}
	}
	result := func(id, content string, bad bool) core.Event {
		return core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: id, Content: content, IsError: bad}}
	}
	preview := func(content string, bytes int, done bool) core.Event {
		args, err := json.Marshal(map[string]string{"path": "site/index.html", "content": content})
		if err != nil {
			t.Fatal(err)
		}
		return core.Event{Kind: "tool_call_preview", ToolPreview: &core.ToolPreview{CallID: "w1", Name: "write_file", Arguments: args, Bytes: bytes, Complete: done}}
	}
	write := `{"path":"site/index.html","content":"<h1>Hi</h1>\n<p>There</p>\n"}`
	events := journal(loopStart(),
		core.Event{Kind: "save_point", SavePoint: &core.SavePoint{Head: "abc"}},
		core.Event{Kind: "brief", Brief: &looprules.Brief{Goal: "A page", ForWhom: "Me", DoneWhen: []string{"It opens"}}},
		tool("b", "set_brief", `{}`), result("b", `{"saved":true}`, false),
		core.Event{Kind: "todo", Todo: []looprules.Todo{{ID: "a", Title: "Build", Status: looprules.Doing}}},
		core.Event{Kind: "tool_call_preview", ToolPreview: &core.ToolPreview{CallID: "t", Name: "set_todo", Arguments: []byte(`{}`), Complete: true}},
		preview("<h1>Hi</h1>\n", 400, false), preview("<h1>Hi</h1>\n<p>The", 600, false), preview("<h1>Hi</h1>\n<p>There</p>\n", 800, true),
		tool("w1", "write_file", write),
		result("w1", "\nTool error: tool permission not granted: "+core.ResearchFirst, true),
		tool("w2", "write_file", write),
		core.Event{Kind: "file_write_finished", File: &core.FileWriteEvidence{ToolCallID: "w2", Path: "site/index.html", Outcome: "applied", After: &evidence.Entry{Size: 2400}}},
		result("w2", `{"path":"site/index.html"}`, false),
		tool("o", "browser_open", `{"url":"http://127.0.0.1/"}`), result("o", `{"tool_error":"no browser"}`, true),
		core.Event{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{Repair: true, Gaps: []looprules.Gap{{Code: "missing_check"}}}},
		core.Event{Kind: "brief", Brief: &looprules.Brief{Goal: "Recheck"}},
		core.Event{Kind: "todo", Todo: []looprules.Todo{{ID: "x", Title: "Hash", Status: looprules.Done}}},
		core.Event{Kind: "turn_range", TurnRange: &core.TurnRange{Commits: 1, Files: []string{"site/index.html"}}},
		state(core.Completed))
	tooSoonToDraw := 100 * time.Millisecond
	for i, e := range events {
		if p := e.ToolPreview; p != nil && p.Bytes == 600 {
			events[i].Time = events[i-1].Time.Add(tooSoonToDraw)
		}
	}
	for _, lang := range []Lang{English, Korean} {
		words := &en
		ready, lines := "index.html ready · 2.4 KB · 2 lines", "Writing index.html"
		if lang == Korean {
			words, ready, lines = &ko, "index.html 완성 · 2.4 KB · 2줄", "index.html 만드는 중"
		}
		turn, _ := checked(t, lang, events)
		type row struct {
			kind  protocol.ItemKind
			state protocol.ItemState
			done  string
		}
		var got []row
		for _, i := range turn.Items {
			got = append(got, row{i.Kind, i.State, i.Display.Done})
		}
		want := []row{
			{protocol.ItemPlan, protocol.ItemCompleted, ""},
			{protocol.ItemNotice, protocol.ItemCompleted, ""},
			{protocol.ItemTool, protocol.ItemFailed, words[researchFirst].Done},
			{protocol.ItemTool, protocol.ItemCompleted, ready},
			{protocol.ItemTool, protocol.ItemFailed, words[otherWay].Done},
			{protocol.ItemNotice, protocol.ItemCompleted, words[recheckFirst].Done},
		}
		if len(got) != len(want) {
			t.Fatalf("%s items: %+v", lang, got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s item %d: %+v, want %+v", lang, i, got[i], want[i])
			}
		}
		plan := turn.Items[0].Detail.Plan
		if plan.Goal != "A page" || plan.ForWhom != "Me" || len(plan.DoneWhen) != 1 || len(plan.Steps) != 1 || plan.Steps[0].Title != "Build" {
			t.Errorf("%s: a recheck replaced the plan the user saw: %+v", lang, plan)
		}
		writing := turn.Items[1]
		if writing.Detail.Tool != "write_file" || writing.Display.Doing != lines || writing.Display.Summary == "" || writing.Text != "<h1>Hi</h1>\n<p>There</p>" {
			t.Errorf("%s write preview: %+v", lang, writing)
		}
		for _, i := range turn.Items[2:5] {
			if i.Display.Next != "" || i.Display.Doing != "" {
				t.Errorf("%s: a finished step asks the user to act: %+v", lang, i.Display)
			}
		}
		if turn.Items[5].Detail.Evidence == nil {
			t.Errorf("%s: the recheck notice lost its record", lang)
		}
	}
	p := NewRun(English, nil)
	updates := 0
	for _, e := range events {
		for _, c := range p.Apply(e) {
			if c.Kind == ItemUpdated && c.Item.Kind == protocol.ItemNotice {
				updates++
			}
		}
	}
	if updates != 1 {
		t.Errorf("write preview drew %d updates, want only the completed one", updates)
	}
}

func TestStepNamesStayOnOneLine(t *testing.T) {
	for name, want := range map[string]string{
		"a/b/short.txt": "short.txt",
		"가나다라마바사아자차카타파하.txt":            "가나다라마바사아자차카…",
		"a-very-long-file-name-here.go": "a-very-long-file-name-h…",
	} {
		p := NewRun(English, nil)
		d := p.stepWords(fileOpened, &protocol.ItemDetail{Tool: "read_file", Paths: []string{name}})
		if d.Done != "Read "+want {
			t.Errorf("%q: %q", name, d.Done)
		}
	}
	p := NewRun(Korean, nil)
	if d := p.stepWords(outsideUsed, &protocol.ItemDetail{Tool: "mcp__calendar__list"}); d.Doing != "calendar 사용 중" || d.Done != "calendar 사용 완료" {
		t.Errorf("a connected tool is not named for its service: %+v", d)
	}
	if d := p.stepWords(programRan, &protocol.ItemDetail{Tool: "run_command"}); d.Doing != d.Title || d.Done != d.Title {
		t.Errorf("a step with nothing to name left its placeholder: %+v", d)
	}
}

func TestLoopProgramReadStaysOnlyWithAPageToOpen(t *testing.T) {
	events := journal(loopStart(),
		core.Event{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: "r", Name: "process_read", Arguments: []byte(`{"id":"p1"}`)}},
		core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: "r", Content: `{}`}},
		state(core.Completed))
	for _, opens := range []string{"", "page"} {
		p := NewRun(Korean, nil)
		p.Preview = func(protocol.Item, core.Event) string { return opens }
		var kinds []ChangeKind
		for _, e := range events {
			for _, c := range p.Apply(e) {
				if c.Item != nil {
					kinds = append(kinds, c.Kind)
				}
			}
		}
		if len(p.turn.Items) != 1 || len(kinds) != 2 || kinds[0] != ItemStarted || kinds[1] != ItemCompleted {
			t.Fatalf("%q: %v %+v", opens, kinds, p.turn.Items)
		}
		item := p.turn.Items[0]
		checkFixtureDisplay(t, item.Display)
		if item.Kind != protocol.ItemNotice || item.Detail.Tool != "process_read" || item.Display.Doing != "" {
			t.Errorf("%q: %+v", opens, item)
		}
		if opens == "" && (item.Open != nil || item.Display != protocol.Display{Title: ko[programChecked].Title}) ||
			opens != "" && (item.Open == nil || item.Open.Kind != opens || item.Display != ko[previewReady]) {
			t.Errorf("%q: open=%+v display=%+v", opens, item.Open, item.Display)
		}
	}
}

func TestLoopStageFollowsTheWork(t *testing.T) {
	tool := func(id, name string) core.Event {
		return core.Event{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: id, Name: name, Arguments: []byte(`{}`)}}
	}
	done := func(id string) core.Event {
		return core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: id, Content: `{}`}}
	}
	answer := core.Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "Done."}}
	steps := []struct {
		event core.Event
		stage string
	}{
		{loopStart(), ""},
		{tool("look", "run_command"), ""},
		{done("look"), ""},
		{core.Event{Kind: "brief", Brief: &looprules.Brief{Goal: "A page"}}, "research"},
		{tool("find", "search_web"), "research"},
		{done("find"), "research"},
		{core.Event{Kind: "todo", Todo: []looprules.Todo{{ID: "a", Title: "Build", Status: looprules.Doing}}}, "plan"},
		{tool("ls", "run_command"), "plan"},
		{done("ls"), "plan"},
		{core.Event{Kind: "tool_call_preview", ToolPreview: &core.ToolPreview{CallID: "w", Name: "write_file", Arguments: []byte(`{"path":"a.html","content":"x"}`)}}, "build"},
		{tool("w", "write_file"), "build"},
		{core.Event{Kind: "file_write_finished", File: &core.FileWriteEvidence{ToolCallID: "w", Path: "a.html", Outcome: "applied"}}, "build"},
		{done("w"), "build"},
		{tool("run", "run_command"), "check"},
		{done("run"), "check"},
		{tool("fix", "edit_file"), "check"},
		{answer, "result"},
		{core.Event{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{Repair: true, Gaps: []looprules.Gap{{Code: "missing_check"}}}}, "check"},
		{core.Event{Kind: "brief", Brief: &looprules.Brief{Goal: "Recheck"}}, "check"},
		{answer, "result"},
	}
	var events []core.Event
	for _, s := range steps {
		events = append(events, s.event)
	}
	events = journal(events...)
	p := NewRun(English, nil)
	for n, e := range events {
		changes := p.Apply(e)
		got := p.loop.plan.Stage
		if got != steps[n].stage {
			t.Fatalf("after event %d (%s): stage %q, want %q", n+1, e.Kind, got, steps[n].stage)
		}
		for _, c := range changes {
			if c.Item != nil && c.Item.Kind == protocol.ItemPlan && c.Item.Detail.Plan.Stage != got {
				t.Fatalf("after event %d: the plan item says %q, the work is at %q", n+1, c.Item.Detail.Plan.Stage, got)
			}
		}
	}
	plan := p.turn.Items[p.loop.index]
	if plan.Kind != protocol.ItemPlan || plan.Detail.Plan.Goal != "A page" || plan.Detail.Plan.Stage != "result" {
		t.Fatalf("final plan: %+v", plan.Detail.Plan)
	}
	for _, item := range p.turn.Items {
		if item.Detail != nil && item.Detail.Tool == "search_web" && (item.Kind != protocol.ItemNotice || item.Display.Title != en[lookingUp].Title) {
			t.Fatalf("looking up is not a passing notice: %+v", item)
		}
	}
}

func TestStudyRefusalsGetTheirOwnWords(t *testing.T) {
	write := `{"path":"site/index.html","content":"<h1>Hi</h1>"}`
	outputs := []string{core.ResearchFirst, core.StudyFirst, core.StudyReadFirst + ": https://docs.example/other", "write failed"}
	events := []core.Event{loopStart(), {Kind: "brief", Brief: &looprules.Brief{Goal: "A page", ForWhom: "Me", DoneWhen: []string{"It opens"}}}}
	for i, out := range outputs {
		id := strconv.Itoa(i)
		events = append(events,
			core.Event{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: id, Name: "write_file", Arguments: []byte(write)}},
			core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: id, IsError: true,
				Content: "\nTool error: tool permission not granted: " + out}})
	}
	events = append(events, state(core.Completed))
	for _, lang := range []Lang{English, Korean} {
		turn, _ := checked(t, lang, journal(events...))
		var shown []string
		for _, i := range turn.Items {
			if i.Kind == protocol.ItemTool && i.State == protocol.ItemFailed {
				shown = append(shown, i.Display.Done)
			}
		}
		if len(shown) != len(outputs) {
			t.Fatalf("%s: refused steps %q", lang, shown)
		}
		for i, done := range shown {
			if done == "" || strings.Contains(outputs[i], done) || strings.Contains(done, outputs[i]) {
				t.Errorf("%s: step %d shows its raw output: %q", lang, i, done)
			}
			for j := range i {
				if shown[j] == done {
					t.Errorf("%s: steps %d and %d share their words", lang, j, i)
				}
			}
		}
	}
}
