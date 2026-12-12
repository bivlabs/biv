package present

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/artifactcheck"
	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/research"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/protocol"
)

func loopStart() core.Event {
	e := state(core.Running)
	e.Run.Request.Loop.Version = 1
	return e
}

func TestPromiseOutcomesRemainDistinctFromCommand(t *testing.T) {
	zero := 0
	events := journal(loopStart(), core.Event{Kind: "command_finished", Command: &core.CommandEvidence{Receipt: tools.CommandReceipt{Argv: []string{"go", "test"}, ExitCode: &zero, Outcome: "exited", OutputState: "complete"}}}, core.Event{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{
		Checks: []artifactcheck.Receipt{{ID: "one", Target: "one.json", Outcome: "fail"}, {ID: "two", Target: "two.xlsx", Outcome: "unchecked"}, {ID: "three", Target: "three.pdf", Outcome: "pass"}},
		Gaps:   []looprules.Gap{{Code: "artifact_fail", Detail: "one"}, {Code: "artifact_unchecked", Detail: "two"}},
	}})
	for _, lang := range []Lang{English, Korean} {
		turn, _ := checked(t, lang, events)
		d := turn.Items[len(turn.Items)-1].Detail.Evidence
		var marks []string
		for _, line := range d.Lines {
			marks = append(marks, line.Mark)
		}
		if !slices.Equal(marks, []string{"failed", "unchecked", "checked", "checked"}) || len(d.Gaps) != 2 {
			t.Fatalf("marks=%v gaps=%+v", marks, d.Gaps)
		}
	}
}

func TestResultReportsLastRecordedFirstFileSize(t *testing.T) {
	write := func(path string, n int64) core.Event {
		return core.Event{Kind: "file_write_finished", File: &core.FileWriteEvidence{Path: path, Outcome: "applied", After: &evidence.Entry{Size: n}}}
	}
	for _, name := range []string{"zero", "no-record", "other", "unknown"} {
		turn, _, _ := Convert(English, journal(loopStart(), write("other", 44), write("zero", 12), write("zero", 0), write("unknown", 32),
			core.Event{Kind: "file_write_unobserved", File: &core.FileWriteEvidence{Path: "unknown", Outcome: "unknown"}},
			core.Event{Kind: "turn_range", TurnRange: &core.TurnRange{Files: []string{name, "zero"}}},
			core.Event{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{}}), nil)
		got := turn.Items[len(turn.Items)-1].Detail.Evidence.Bytes
		want, known := map[string]int64{"zero": 0, "other": 44}[name]
		if (got != nil) != known || got != nil && *got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestLoopEvidencePlanUsage(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	reset, next := now.Add(time.Hour), now.Add(2*time.Hour)
	sample := func(used float64, reset *time.Time) *core.PlanReading {
		return &core.PlanReading{Provider: "openai", ObservedAt: now, Windows: []quota.Window{
			{Name: "week", UsedPercent: 2, ResetAt: &next}, {Name: "session", UsedPercent: used, ResetAt: reset},
		}}
	}
	for _, tc := range []struct {
		name       string
		start, end *core.PlanReading
		want       bool
	}{
		{"comparable", sample(7, &reset), sample(9, &reset), true},
		{"old-journal", nil, nil, false},
		{"missing-start", nil, sample(9, &reset), false},
		{"missing-end", sample(7, &reset), nil, false},
		{"refill", sample(7.4, &reset), sample(7.3, &reset), false},
		{"changed-reset", sample(7, &reset), sample(9, &next), false},
		{"unknown-reset", sample(7, nil), sample(9, nil), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			activity := &protocol.PlanActivity{Window: "week", AgeMS: 60000, UsedPercent: 0.5}
			if tc.start != nil {
				tc.start.Elsewhere = activity
			}
			events := journal(loopStart(),
				core.Event{Kind: "message", Message: &provider.Message{Role: provider.User, Content: "Change file."}, PlanReading: tc.start},
				core.Event{Kind: "turn_range", TurnRange: &core.TurnRange{Commits: 1, Files: []string{"page.html"}}},
				core.Event{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{}, PlanReading: tc.end},
				state(core.Completed))
			for _, lang := range []Lang{English, Korean} {
				turn, _ := checked(t, lang, events)
				card := turn.Items[len(turn.Items)-1]
				if card.Kind != protocol.ItemEvidence {
					t.Fatal(card)
				}
				u := card.Detail.Evidence.Usage
				if !tc.want {
					if u != nil {
						t.Fatalf("not comparable: %+v", u)
					}
					continue
				}
				if len(u) != 1 || u[0].Provider != "openai" || !reflect.DeepEqual(u[0].Elsewhere, activity) ||
					len(u[0].Windows) != 2 || !reflect.DeepEqual(u[0].Windows, []protocol.PlanWindowChange{
					{Window: "week", ResetsAt: next, BeforeUsedPercent: 2, AfterUsedPercent: 2, EstimatedUsedPercent: new(0.0)},
					{Window: "session", ResetsAt: reset, BeforeUsedPercent: 7, AfterUsedPercent: 9, EstimatedUsedPercent: new(2.0)},
				}) {
					t.Fatal(u)
				}
			}
		})
	}
}

func TestLoopPlanReplacesWithoutMutatingOldChanges(t *testing.T) {
	events := journal(loopStart(),
		core.Event{Kind: "brief", Brief: &looprules.Brief{}},
		core.Event{Kind: "todo", Todo: []looprules.Todo{{ID: "a", Title: "First", Status: looprules.Pending}}},
		core.Event{Kind: "brief", Brief: &looprules.Brief{PlanPage: "A new plan"}},
		core.Event{Kind: "todo", Todo: []looprules.Todo{{ID: "b", Title: "Second", Status: looprules.Dropped}}},
		core.Event{Kind: "todo", Todo: []looprules.Todo{}}, state(core.Completed))
	r := NewRun(English, nil)
	var changes []Change
	for _, e := range events {
		for _, c := range r.Apply(e) {
			if c.Item != nil {
				changes = append(changes, c)
			}
		}
	}
	if len(changes) != 5 || len(r.turn.Items) != 1 {
		t.Fatalf("plan changes: %+v", changes)
	}
	for i, c := range changes {
		if c.Item.ID != "run1:3" || c.Kind != []ChangeKind{ItemStarted, ItemUpdated, ItemUpdated, ItemUpdated, ItemCompleted}[i] {
			t.Fatalf("change %d: %+v", i, c)
		}
	}
	first := changes[0].Item
	last := changes[4].Item
	if first.Text != "Not started: First" || first.Detail.Plan.Steps[0].Status != "pending" ||
		changes[2].Item.Text != "A new plan\nSkipped: Second" || last.Text != "A new plan" || len(last.Detail.Plan.Steps) != 0 {
		t.Fatalf("first=%+v replacement=%+v final=%+v", first, changes[2].Item, last)
	}
}

func TestLoopEvidenceIsNotTheAnswer(t *testing.T) {
	cmd := func(name string, exit int, output string) core.Event {
		return core.Event{Kind: "command_finished", Command: &core.CommandEvidence{Receipt: tools.CommandReceipt{
			Argv: []string{"go", name}, Outcome: "exited", ExitCode: &exit, OutputState: output}}}
	}
	look := core.Event{Kind: "browser_read", BrowserRead: &core.BrowserRead{Operation: "observe", Result: browser.Result{Complete: true}}}
	write := core.Event{Kind: "file_write_finished", File: &core.FileWriteEvidence{Path: "main.go", Outcome: "applied"}}
	gaps := []looprules.Gap{{Code: "missing_check"}, {Code: "open_todo", Detail: "last"}}
	events := journal(loopStart(), cmd("test", 0, "complete"), look, write,
		core.Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "Everything passed."}},
		cmd("vet", 1, "complete"), cmd("build", 0, "partial"),
		core.Event{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{Repair: true, Gaps: gaps}},
		write, look,
		core.Event{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: "check", Name: "run_command", Arguments: []byte(`{"argv":["go","test"]}`)}},
		core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: "check", Content: `{"exit_code":0}`}},
		core.Event{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{Gaps: gaps[1:]}}, state(core.Completed))
	for _, lang := range []Lang{English, Korean} {
		turn, _ := checked(t, lang, events)
		var evidence []*protocol.EvidenceDetail
		var kinds []protocol.ItemKind
		for _, item := range turn.Items {
			if item.Detail != nil && item.Detail.Evidence != nil {
				evidence = append(evidence, item.Detail.Evidence)
				kinds = append(kinds, item.Kind)
			}
		}
		if !slices.Equal(kinds, []protocol.ItemKind{protocol.ItemNotice, protocol.ItemEvidence}) {
			t.Fatal(kinds, evidence)
		}
		a, b := evidence[0], evidence[1]
		if !a.Repair || a.Rendered || len(a.Commands) != 2 || a.Commands[0].Result != "failed" || a.Commands[1].Result != "unconfirmed" ||
			b.Repair || !b.Rendered || len(b.Commands) != 1 || b.Commands[0].Result != "passed" || b.Commands[0].Command != "go test" ||
			len(b.Gaps) != 1 || b.Gaps[0].Detail != "last" {
			t.Fatalf("repair=%+v final=%+v", a, b)
		}
	}
}

func TestLoopEvidenceLines(t *testing.T) {
	cmd := func(argv []string, exit int, outputState string) core.Event {
		return core.Event{Kind: "command_finished", Command: &core.CommandEvidence{Receipt: tools.CommandReceipt{
			Argv: argv, ExitCode: &exit, Outcome: "exited", OutputState: outputState, Output: []byte("raw\noutput")}}}
	}
	pass := cmd([]string{"go", "test"}, 0, "complete")
	fail := cmd([]string{"go", "vet"}, 1, "complete")
	partial := cmd([]string{"go", "build"}, 0, "partial")
	open := core.Event{Kind: "browser_action", BrowserAction: &core.BrowserAction{
		Action: "open", Page: &browser.PageInfo{Mode: "local", Settled: true}}}
	shot := core.Event{Kind: "browser_action", BrowserAction: &core.BrowserAction{
		Action: "screenshot", Screenshot: &core.BrowserScreenshot{Image: images.Ref{ID: "capture"}}}}
	longName := strings.Repeat("가", 50) + "/go"
	for _, tc := range []struct {
		name   string
		lang   Lang
		events []core.Event
		gaps   []looprules.Gap
		want   []protocol.EvidenceLine
		shots  []string
	}{
		{"all checked with screenshot", English, []core.Event{open, shot, pass}, nil, []protocol.EvidenceLine{
			{Text: "Passed: go", Mark: "checked"}, {Text: "I checked how the page looks.", Mark: "checked"},
		}, []string{"capture"}},
		{"one failed", English, []core.Event{pass, fail, partial}, []looprules.Gap{{Code: "missing_check"}}, []protocol.EvidenceLine{
			{Text: "Passed: go", Mark: "checked"}, {Text: "Did not pass: go", Mark: "failed"},
			{Text: "Result not confirmed: go", Mark: "unchecked"},
			{Text: "I haven't confirmed that the last change works.", Mark: "unchecked"},
		}, nil},
		{"gaps only", Korean, nil, []looprules.Gap{
			{Code: "audit_finding", Detail: "Final answer: no test command passed"},
			{Code: "open_todo", Detail: "안내문"}, {Code: "missing_check"}, {Code: "missing_rendered_look", Detail: "guide.html"},
		}, []protocol.EvidenceLine{
			{Text: "확인하지 못한 부분이 있어요. 자세한 내용을 확인해 주세요.", Mark: "unchecked"},
			{Text: "아직 마치지 않은 단계: 안내문", Mark: "unchecked"},
			{Text: "마지막 변경이 잘 작동하는지 확인하지 못했어요.", Mark: "unchecked"},
			{Text: "마지막으로 바꾼 뒤 화면을 확인하지 못한 파일: guide.html", Mark: "unchecked"},
		}, nil},
		{"wide command name", English, []core.Event{cmd([]string{longName, "test"}, 0, "complete")}, nil, []protocol.EvidenceLine{
			{Text: "Passed: " + strings.Repeat("가", 39) + "…", Mark: "checked"},
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := append([]core.Event{loopStart()}, tc.events...)
			events = append(events, core.Event{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{Gaps: tc.gaps}})
			turn, _ := checked(t, tc.lang, journal(events...))
			item := turn.Items[len(turn.Items)-1]
			if item.Kind != protocol.ItemEvidence || item.State != protocol.ItemCompleted {
				t.Fatalf("verdict item: %+v", item)
			}
			d := item.Detail.Evidence
			if !slices.Equal(d.Lines, tc.want) || !slices.Equal(d.Screenshots, tc.shots) {
				t.Fatalf("lines = %+v; screenshots = %v", d.Lines, d.Screenshots)
			}
			for _, line := range d.Lines {
				if err := CheckDisplayWidth(protocol.Display{Next: line.Text}); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestLoopResearchAndFileNotices(t *testing.T) {
	read := func(urls ...string) core.Event {
		return core.Event{Kind: "research_read", ResearchRead: &core.ResearchRead{URLs: urls}}
	}
	events := journal(loopStart(), read("https://docs.example/a"), read("https://docs.example/a", "https://docs.example/b"),
		core.Event{Kind: "research_read", ResearchRead: &core.ResearchRead{URLs: []string{"https://bad.example"}, Error: "failed"}},
		core.Event{Kind: "research_waiver", ResearchWaiver: looprules.NearLimit},
		core.Event{Kind: "save_point", SavePoint: &core.SavePoint{Notice: "driver error"}},
		core.Event{Kind: "turn_undo", TurnUndo: &core.TurnUndo{Conflicts: []string{"page.html"}}},
		core.Event{Kind: "turn_range", TurnRange: &core.TurnRange{LeftOut: []string{".env"}}}, state(core.Failed))
	for _, tc := range []struct {
		lang                                 Lang
		sources, waiver, unavailable, choice string
	}{
		{English, "Checked 2 sources: docs.example", en[nearLimit].Done, en[undoUnavailable].Title, en[leaveAlone].Title},
		{Korean, "자료 2개를 확인했어요: docs.example", ko[nearLimit].Done, ko[undoUnavailable].Title, ko[leaveAlone].Title},
	} {
		turn, _ := checked(t, tc.lang, events)
		items := turn.Items
		if len(items) != 6 || items[0].Text != tc.sources || items[0].State != protocol.ItemCompleted || items[1].Text != tc.waiver ||
			items[2].Text != tc.unavailable || !strings.Contains(items[3].Text, "page.html") ||
			len(items[3].Detail.Notice.Choices) != 3 || items[3].Detail.Notice.Choices[2] != tc.choice ||
			!reflect.DeepEqual(items[4].Detail.Notice.LeftOut, []string{".env"}) || !strings.Contains(items[4].Text, ".env") {
			t.Fatalf("%s: %+v", tc.lang, items)
		}
	}
}

func TestLoopSourcesNoticeListsEachPageOnce(t *testing.T) {
	const titled, undated = "https://docs.example/a", "https://news.example/b"
	page := research.Publication{Title: "Opening hours", Date: "2026-03-01"}
	read := func(address string, pub research.Publication) core.Event {
		return core.Event{Kind: "research_read", ResearchRead: &core.ResearchRead{URLs: []string{address}},
			ResearchSummary: &core.ResearchSummary{Publication: &pub}}
	}
	events := journal(loopStart(), read(titled, page), read(undated, research.Publication{}), read(titled, page), state(core.Failed))
	for _, tc := range []struct {
		lang  Lang
		words phrases
	}{{English, en}, {Korean, ko}} {
		turn, _ := checked(t, tc.lang, events)
		lines := strings.Split(turn.Items[0].Text, "\n")
		if len(lines) != 3 || lines[0] != strings.Replace(tc.words[sourceMany].Title, "#", "2", 1)+": docs.example, news.example" {
			t.Fatalf("%s: %q", tc.lang, lines)
		}
		if first := lines[1]; !strings.HasPrefix(first, page.Title) || !strings.Contains(first, page.Date) || !strings.HasSuffix(first, titled) {
			t.Fatalf("%s: titled page line %q", tc.lang, first)
		}
		if second := lines[2]; strings.Count(second, undated) != 1 || !strings.HasPrefix(second, undated) || !strings.Contains(second, tc.words[sourceUndated].Title) {
			t.Fatalf("%s: undated page line %q", tc.lang, second)
		}
	}
}

func TestLoopSourcesNoticeShowsDepartures(t *testing.T) {
	const address = "https://docs.example/a"
	departure := looprules.StudyDeparture{What: "One list", Why: "Phones are narrow"}
	read := core.Event{Kind: "research_read", ResearchRead: &core.ResearchRead{URLs: []string{address}},
		ResearchSummary: &core.ResearchSummary{Publication: &research.Publication{Title: "Boards", Date: "2026-03-01"}}}
	brief := func(d *looprules.StudyDeparture, more ...looprules.StudyCase) core.Event {
		return core.Event{Kind: "brief", Brief: &looprules.Brief{Kind: looprules.Change, Goal: "Build", ForWhom: "Reader",
			DoneWhen: []string{"Built"}, Scale: looprules.Feature, Study: &looprules.Study{
				Cases:      append([]looprules.StudyCase{{Name: "Kanban", Takeaway: "Columns", Source: address, Departs: d}}, more...),
				Design:     looprules.StudyDesign{Choice: "One page", Why: "Small"},
				References: []looprules.StudyReference{{Title: "Boards", URL: address}}}}}
	}
	followedRow := func(t *testing.T, row string) {
		t.Helper()
		if !strings.Contains(row, "Kanban") || !strings.HasSuffix(row, ": Columns") || strings.Contains(row, departure.What) {
			t.Fatalf("followed row %q", row)
		}
	}
	notices := func(t *testing.T, lang Lang, events ...core.Event) []string {
		turn, _ := checked(t, lang, journal(append(append([]core.Event{loopStart()}, events...), state(core.Failed))...))
		var texts []string
		for _, i := range turn.Items {
			if i.Kind == protocol.ItemNotice && i.Detail != nil && i.Detail.Notice != nil && i.Detail.Notice.Kind == "sources" {
				texts = append(texts, i.Text)
			}
		}
		return texts
	}
	for _, lang := range []Lang{English, Korean} {
		plain := notices(t, lang, read)
		if len(plain) != 1 {
			t.Fatalf("%s: sources notices %q", lang, plain)
		}
		for name, events := range map[string][]core.Event{
			"follows": {read, brief(nil)}, "departure dropped": {read, brief(&departure), brief(nil)},
		} {
			got := notices(t, lang, events...)
			if len(got) != 1 || !strings.HasPrefix(got[0], plain[0]+"\n") {
				t.Fatalf("%s %s: %q, want one notice extending %q", lang, name, got, plain)
			}
			rows := strings.Split(strings.TrimPrefix(got[0], plain[0]+"\n"), "\n")
			if len(rows) != 1 {
				t.Fatalf("%s %s: rows %q", lang, name, rows)
			}
			followedRow(t, rows[0])
		}
		both := notices(t, lang, read, brief(&departure, looprules.StudyCase{Name: "Trello", Takeaway: "Cards\nmove", Source: address}))
		if len(both) != 1 {
			t.Fatalf("%s both: %q", lang, both)
		}
		if rows := strings.Split(strings.TrimPrefix(both[0], plain[0]+"\n"), "\n"); len(rows) != 2 ||
			!strings.HasSuffix(rows[0], departure.Why) || !strings.Contains(rows[1], "Trello") || !strings.HasSuffix(rows[1], ": Cards move") {
			t.Fatalf("%s both: rows %q", lang, rows)
		}
		for name, events := range map[string][]core.Event{
			"brief after the read": {read, brief(&departure)}, "brief before the read": {brief(&departure), read},
			"brief recorded twice": {read, brief(&departure), brief(&departure)},
		} {
			got := notices(t, lang, events...)
			if len(got) != 1 || !strings.HasPrefix(got[0], plain[0]+"\n") {
				t.Fatalf("%s %s: %q, want one notice extending %q", lang, name, got, plain)
			}
			rows := strings.Split(strings.TrimPrefix(got[0], plain[0]+"\n"), "\n")
			if len(rows) != 1 || !strings.Contains(rows[0], "Kanban") || !strings.Contains(rows[0], departure.What) || !strings.HasSuffix(rows[0], departure.Why) {
				t.Fatalf("%s %s: departure rows %q", lang, name, rows)
			}
		}
	}
}

func TestUndoInvalidatesEarlierChecksOnlyWhenItRestoresFiles(t *testing.T) {
	for _, u := range []core.TurnUndo{{Commit: "restored", Files: []string{"page.html"}}, {Conflicts: []string{"page.html"}}} {
		events := journal(loopStart(),
			core.Event{Kind: "browser_read", BrowserRead: &core.BrowserRead{Operation: "observe", Result: browser.Result{Complete: true}}},
			core.Event{Kind: "turn_undo", TurnUndo: &u},
			core.Event{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{}})
		turn, _ := checked(t, English, events)
		evidence := turn.Items[len(turn.Items)-1].Detail.Evidence
		if evidence.Rendered != (u.Commit == "") {
			t.Fatalf("undo %+v: rendered=%v", u, evidence.Rendered)
		}
	}
}
