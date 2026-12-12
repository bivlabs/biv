package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

func TestLoopRenderedCheckRequiresCurrentWorkspacePage(t *testing.T) {
	req := Request{Browser: &browser.Policy{Modes: []string{"local"}}}
	f := completionEvidence{}
	see := func(event Event) { f.observe(req, event, false) }
	open := func(mode string) {
		see(Event{Kind: "browser_action", BrowserAction: &BrowserAction{Action: "open", Page: &browser.PageInfo{Mode: mode, Settled: true}}})
	}
	shot := Event{Kind: "browser_action", BrowserAction: &BrowserAction{Action: "screenshot", Screenshot: &BrowserScreenshot{}}}
	write := Event{Kind: "file_write_finished", File: &FileWriteEvidence{Outcome: "applied", Path: "index.html"}}
	open("local")
	see(write)
	see(shot)
	if f.RenderedAfterWrite {
		t.Fatal("capture of an offline tab loaded before the write counted")
	}
	open("fresh")
	see(shot)
	if f.RenderedAfterWrite {
		t.Fatal("capture of a research page counted")
	}
	open("local")
	see(shot)
	if !f.RenderedAfterWrite {
		t.Fatal("capture of the reopened workspace page did not count")
	}
	see(write)
	see(Event{Kind: "browser_read", BrowserRead: &BrowserRead{Operation: "observe", Result: browser.Result{Complete: true}}})
	if !f.RenderedAfterWrite {
		t.Fatal("current offline HTML observation did not count")
	}
}

func TestLoopCompletionReopensMidRepair(t *testing.T) {
	path := filepath.Join(t.TempDir(), "turn.jsonl")
	run := Run{ID: "turn", SessionID: "turn", State: Running, Request: Request{Workspace: t.TempDir(), Mode: "work",
		Loop: LoopRequest{Version: 1}, Browser: &browser.Policy{Modes: []string{"local"}}}}
	for round := 0; round < 3; round++ {
		func() {
			j, err := openJournal(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := j.close(); err != nil {
					t.Error(err)
				}
			}()
			add := func(ev Event) {
				t.Helper()
				if err := j.append(ev); err != nil {
					t.Fatal(err)
				}
			}
			if round == 0 {
				add(Event{Kind: "state", Run: &run})
				add(Event{Kind: "brief", Brief: &looprules.Brief{Kind: looprules.Change}})
				add(Event{Kind: "browser_capability", BrowserCapability: &BrowserCapability{Executable: "fixture"}})
				add(Event{Kind: "browser_read", BrowserRead: &BrowserRead{Operation: "observe", Result: browser.Result{Complete: true}}})
				add(Event{Kind: "file_write_finished", File: &FileWriteEvidence{Outcome: "applied", Path: "view.css"}})
				add(Event{Kind: "browser_read", BrowserRead: &BrowserRead{Operation: "read", Result: browser.Result{Complete: true}}})
				add(Event{Kind: "browser_read", BrowserRead: &BrowserRead{Operation: "observe", Error: "browser disconnected"}})
			}
			state, err := replayHistory([]historyRun{{run: run, journal: j, through: j.run.Sequence}}, false)
			if err != nil {
				t.Fatal(err)
			}
			if round > 0 {
				last := state.messages[len(state.messages)-1]
				if last.Role != provider.User || !strings.Contains(last.Content, "view.css") {
					t.Fatalf("reopened without pending repair: %+v", last)
				}
			}
			add(Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "Done."}})
			engine := &Engine{runs: map[RunID]*activeRun{run.ID: {journal: j}}}
			settled, err := engine.finishTurn(t.Context(), j, &state, workFinal{}, nil, false)
			if err != nil || settled != (round == 2) {
				t.Fatalf("round %d: settled=%t err=%v", round, settled, err)
			}
			seqs := j.index.selected["completion_verdict"]
			if len(seqs) != round+1 {
				t.Fatalf("round %d receipts: %v", round, seqs)
			}
			ev, err := j.eventLocked(seqs[round])
			want := []looprules.Gap{{Code: "missing_check"}, {Code: "missing_rendered_look", Detail: "view.css"}}
			if err != nil || ev.CompletionVerdict.Repair == settled || !slices.Equal(ev.CompletionVerdict.Gaps, want) {
				t.Fatalf("reopened verdict: %+v, %v", ev, err)
			}
			if settled && (j.index.terminalOutput == "Done." || !strings.Contains(j.index.terminalOutput, "view.css")) {
				t.Fatalf("unchecked terminal output: %q", j.index.terminalOutput)
			}
		}()
	}
}

func TestLoopGateReopensBetweenAttempts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "turn.jsonl")
	j, err := openJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if j != nil {
			if err := j.close(); err != nil {
				t.Error(err)
			}
		}
	})
	reopen := func() {
		t.Helper()
		if err := j.close(); err != nil {
			t.Fatal(err)
		}
		j, err = openJournal(path)
		if err != nil {
			t.Fatal(err)
		}
	}
	run := Run{ID: "turn", SessionID: "turn", State: Running, Request: Request{RequestID: "request",
		Workspace: t.TempDir(), Mode: "work", Prompt: "Create a project", Loop: LoopRequest{Version: 1}}}
	if err := j.append(Event{Kind: "state", Run: &run, WorkspaceEntry: &WorkspaceInspection{Kind: "empty"}}); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		j.mu.Lock()
		defer j.mu.Unlock()
		err := checkLoopLocked(j, registry.WriteGrant)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Fatalf("gate after sequence %d: %v, want %q", j.run.Sequence, err, want)
		}
	}
	check("set_brief")
	reopen()
	check("default brief")
	reopen()
	check("plan_page")
	j.mu.Lock()
	b, err := lastBriefLocked(j)
	if err == nil && b != nil {
		b.PlanPage = "Create the project, then verify it."
		err = appendLoopEventLocked(j, Event{Kind: "brief", Brief: b})
	}
	j.mu.Unlock()
	if err != nil || b == nil {
		t.Fatalf("missing recovered default brief: %v", err)
	}
	reopen()
	check("")
	if got := j.index.loop.plan; got.Size != looprules.Large || got.MinTodos != 2 {
		t.Fatalf("lost the admitted folder decision: %+v", got)
	}
}

func TestLoopInterviewGateReplaysQuestionSettlement(t *testing.T) {
	for _, settled := range []string{"answered", "recalled"} {
		t.Run(settled, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "turn.jsonl")
			run := Run{ID: "turn", State: Running, Request: Request{Workspace: t.TempDir(), Loop: LoopRequest{Version: 1}}}
			round := func(events []Event, blocked bool) {
				t.Helper()
				j, err := openJournal(path)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := j.close(); err != nil {
						t.Error(err)
					}
				}()
				for _, ev := range events {
					if err := j.append(ev); err != nil {
						t.Fatal(err)
					}
				}
				err = checkLoopLocked(j, registry.WriteGrant)
				if (err != nil) != blocked || blocked && (!errors.Is(err, tools.ErrPermission) || !strings.Contains(err.Error(), "ask_user")) {
					t.Fatalf("gate after replay: %v, want blocked=%t", err, blocked)
				}
			}
			round([]Event{
				{Kind: "state", Run: &run, WorkspaceEntry: &WorkspaceInspection{Kind: "empty"}},
				{Kind: "brief", Brief: &looprules.Brief{Kind: looprules.Change, PlanPage: "Build and check."}},
			}, false)
			round([]Event{
				{Kind: "context_prefix", Prefix: &ContextPrefix{Tools: questionDefinitions()}},
				{Kind: "tool_started", ToolCall: &provider.ToolCall{Name: "ask_user", ID: "ask"}},
				{Kind: "question_requested", Question: &QuestionRequest{ID: "site", ToolCallID: "ask"}, Computer: &protocol.ComputerNotice{Event: "site_asked"}},
				{Kind: "question_answered", Answer: &QuestionAnswer{QuestionID: "site"}},
				{Kind: "question_requested", Question: &QuestionRequest{ID: "trust", ToolCallID: "ask"}, Extension: &protocol.ExtensionNotice{Event: "trust_asked"}},
				{Kind: "question_answered", Answer: &QuestionAnswer{QuestionID: "trust"}},
			}, true)
			round([]Event{{Kind: "question_requested", Question: &QuestionRequest{ID: "design", ToolCallID: "ask"}}}, true)
			event := Event{Kind: "question_recalled", Text: "preference-theme"}
			if settled == "answered" {
				event = Event{Kind: "question_answered", Answer: &QuestionAnswer{QuestionID: "design", Text: "Blue"}}
			}
			round([]Event{event}, false)
			round(nil, false)
		})
	}
}

func TestDeferredInterviewChoiceReplays(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.jsonl")
	run := Run{ID: "turn", State: Running, Request: Request{Loop: LoopRequest{Version: 1}}}
	check := func(open bool, events ...Event) {
		t.Helper()
		j, err := openJournal(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := j.close(); err != nil {
				t.Error(err)
			}
		}()
		for _, ev := range events {
			if err := j.append(ev); err != nil {
				t.Fatal(err)
			}
		}
		if got := j.index.loop.open; got["audience"] != open || len(got) > 1 {
			t.Fatalf("open choice IDs after replay: %v", got)
		}
		if err := interviewGateLocked(j); errors.Is(err, tools.ErrPermission) != open {
			t.Fatalf("gate after replay: %v", err)
		}
	}
	ask := func(id, choice string) []Event {
		return []Event{
			{Kind: "tool_started", ToolCall: &provider.ToolCall{Name: "ask_user", ID: id}},
			{Kind: "question_requested", Question: &QuestionRequest{ID: id, ToolCallID: id, ChoiceID: choice, Spec: QuestionSpec{Required: true}}},
		}
	}
	check(true, append([]Event{{Kind: "state", Run: &run}}, ask("first", "audience")...)...)
	check(true, Event{Kind: "question_answered", Answer: &QuestionAnswer{QuestionID: "first", Skipped: true}})
	check(true, Event{Kind: "question_recalled", Text: "preference-theme"})
	check(true)
	check(false, append(ask("second", "audience"), Event{Kind: "question_answered", Answer: &QuestionAnswer{QuestionID: "second", Text: "team"}})...)
	check(false)
}

func TestLoopRequestValidation(t *testing.T) {
	base := Request{RequestID: "turn", Workspace: t.TempDir(), Mode: "work", ModelSlot: "default", Prompt: "edit"}
	for _, reads := range []int{0, 2, 4, 8} {
		base.Loop = LoopRequest{Version: 1, Reads: reads}
		got, err := ParseRequest(base)
		if err != nil || got.Loop != base.Loop {
			t.Fatalf("cap %d: %+v, %v", reads, got.Loop, err)
		}
	}
	for name, change := range map[string]func(*Request){
		"version": func(r *Request) { r.Loop.Version = 2 },
		"cap":     func(r *Request) { r.Loop.Reads = 9 },
		"goal":    func(r *Request) { r.Goal = &GoalReference{} },
		"review":  func(r *Request) { r.ReviewReference = &ReviewReference{} },
		"source":  func(r *Request) { r.SourceRunID, r.SourceSequence = "source", 1 },
		"plan":    func(r *Request) { r.Mode = "plan" },
	} {
		t.Run(name, func(t *testing.T) {
			req := base
			change(&req)
			if _, err := ParseRequest(req); !errors.Is(err, ErrInvalid) {
				t.Fatalf("accepted %+v: %v", req, err)
			}
		})
	}
	if _, _, err := (&Engine{}).recordRunLocked(base, 1, &taskOrigin{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("child admitted with loop: %v", err)
	}
	base.MaxTasks = 1
	parent := Run{ID: "parent", Request: base, State: Running}
	e := &Engine{runs: map[RunID]*activeRun{parent.ID: {ctx: t.Context()}}}
	child, err := e.taskRequestLocked(&taskOrigin{parent: parent, request: TaskRequest{RequestID: "child", Mode: "work", Prompt: "inspect"}})
	if err != nil || child.Loop != (LoopRequest{}) {
		t.Fatalf("ordinary child inherited parent option: %+v, %v", child.Loop, err)
	}
	for _, value := range []string{`null`, `{}`, `{"version":1}`, `{"reads":2}`, `{"version":2,"reads":0}`,
		`{"version":1,"reads":null}`, `{"version":1,"reads":-1}`, `{"version":1,"reads":1.5}`,
		`{"version":1,"reads":0,"reads":4}`, `{"version":1,"reads":0,"extra":0}`} {
		var req Request
		if err := json.Unmarshal([]byte(`{"loop":`+value+`}`), &req); err == nil {
			t.Errorf("accepted loop %s", value)
		}
	}
}

func TestTypedTurnDelegatesWithoutOwnerMark(t *testing.T) {
	parent := Run{ID: "root", State: Running, Attendance: protocol.Attended, Request: Request{
		ClientID: "screen", Mode: "work", ModelSlot: "default", Workspace: t.TempDir(),
		Loop: LoopRequest{Version: 1}, MaxTasks: 1, Prompt: "inspect", OwnerInput: &OwnerInput{},
	}}
	e := &Engine{runs: map[RunID]*activeRun{parent.ID: {ctx: t.Context(), journal: &journal{run: parent}}}}
	task := TaskRequest{RequestID: "helper", Prompt: "read"}
	origin := &taskOrigin{parent: parent, request: task}
	child, err := e.taskRequestLocked(origin)
	if err != nil {
		t.Fatal(err)
	}
	kind, err := admissionAttendance(e.runs, child, origin, nil)
	if err != nil || kind != protocol.Attended || child.OwnerInput != nil {
		t.Fatalf("child attendance=%q marked=%t: %v", kind, child.OwnerInput != nil, err)
	}
	child.OwnerInput = parent.Request.OwnerInput
	if _, err := admissionAttendance(e.runs, child, origin, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("marked child: got %v, want conflict", err)
	}
}

func TestLoopAbsentJournalWriter(t *testing.T) {
	const req = `{"request_id":"old","provider":"","auth":"","model":"","prompt":"","workspace":"","mode":"work","allow_write":false,"allow_exec":false,"max_turns":0,"max_tokens":0,"timeout_seconds":0}`
	const stamp = `"0001-01-01T00:00:00Z"`
	const want = `{"sequence":1,"run_id":"r","kind":"state","time":` + stamp +
		`,"run":{"id":"r","session_id":"r","session_index":1,"state":"running","request":` + req +
		`,"created_at":` + stamp + `,"updated_at":` + stamp + `,"sequence":1}}`
	raw, err := json.Marshal(Event{Sequence: 1, RunID: "r", Kind: "state", Run: &Run{ID: "r",
		SessionID: "r", SessionIndex: 1, State: Running, Sequence: 1, Request: Request{RequestID: "old", Mode: "work"}}})
	if err != nil || string(raw) != want {
		t.Fatalf("legacy writer changed:\n%s\nwant:\n%s\n%v", raw, want, err)
	}
}

func TestLoopJournalRecovery(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "runs"), 0700); err != nil {
		t.Fatal(err)
	}
	j, err := openJournal(filepath.Join(dir, "runs", "turn.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	r := Run{ID: "turn", SessionID: "turn", SessionIndex: 1, State: Running,
		Request: Request{RequestID: "ask", Mode: "work", Workspace: t.TempDir(), Loop: LoopRequest{Version: 1, Reads: 0}}}
	if err := j.append(Event{Kind: "state", Run: &r}); err != nil {
		t.Fatal(err)
	}
	receipts := []Event{
		{Kind: "save_point", SavePoint: &SavePoint{Root: r.Request.Workspace, Branch: "main", Head: "before",
			Created: true, UserCommit: "owner", LeftOut: []string{"large"}, Notice: "excluded"}},
		{Kind: "brief", Brief: &looprules.Brief{Kind: looprules.Change, Goal: "edit", ForWhom: "owner",
			DoneWhen: []string{"view works"}, Assumptions: []string{"local"}, FilesEstimate: 4,
			Unfamiliar: []string{"format"}, Risky: true, PlanPage: "inspect and edit",
			Learned: []looprules.Lesson{{Item: "format", Takeaway: "tip", Quote: "source"}}}},
		{Kind: "todo", Todo: []looprules.Todo{{ID: "inspect", Title: "Inspect the format", Status: looprules.Doing}}},
		{Kind: "todo", Todo: []looprules.Todo{}},
		{Kind: "research_read", ResearchRead: &ResearchRead{ResultSequence: 2, ToolCallID: "read", Tool: "read_source",
			URLs: []string{"https://docs.example.org/"}, Error: "unavailable"}},
		{Kind: "research_waiver", ResearchWaiver: looprules.NearLimit},
		{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{Repair: true,
			Gaps: []looprules.Gap{{Code: "open_todo", Detail: "inspect"}}}},
		{Kind: "turn_range", TurnRange: &TurnRange{Start: "before", End: "after", Subject: "edit", Commits: 2,
			Files: []string{"page"}, LeftOut: []string{"large"}, Notice: "excluded", TrailerMatches: []string{"after"}}},
		{Kind: "turn_undo", TurnUndo: &TurnUndo{Target: "previous", Commit: "revert", Files: []string{"page"},
			Conflicts: []string{"other"}, Choices: []string{"leave it"}, Notice: "files only"}},
	}
	wantIndex := map[string][]uint64{}
	for i, event := range receipts {
		if err := j.append(event); err != nil {
			t.Fatal(err)
		}
		wantIndex[event.Kind] = append(wantIndex[event.Kind], uint64(i+2))
	}
	check := func(j *journal) {
		t.Helper()
		for kind, seqs := range wantIndex {
			if !slices.Equal(j.index.selected[kind], seqs) {
				t.Fatalf("%s index: got %v, want %v", kind, j.index.selected[kind], seqs)
			}
			for _, seq := range seqs {
				got, err := j.eventLocked(seq)
				if err != nil {
					t.Fatal(err)
				}
				want := receipts[seq-2]
				want.Sequence, want.Time, want.RunID = seq, got.Time, r.ID
				got.raw = nil
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("%s receipt %d: got %+v; want %+v", kind, seq, got, want)
				}
			}
		}
	}
	check(j)
	if err := j.close(); err != nil {
		t.Fatal(err)
	}
	e, err := newTestEngine(t, t.Context(), Config{Directory: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	got, _, err := e.Status(r.ID)
	if err != nil || got.State != Interrupted || got.Request.Loop != r.Request.Loop {
		t.Fatalf("recovered run: %+v, %v", got, err)
	}
	check(e.runs[r.ID].journal)
}

func TestResearchMatchesTopicBoundaries(t *testing.T) {
	for _, tc := range []struct {
		body, topic string
		want        bool
	}{
		{"Cloudflare를 쓰려면", "Cloudflare", true},
		{"도커를 설치", "도커", true},
		{"Go는", "Go", true},
		{"ongoing", "Go", false},
		{"윈도커", "도커", false},
		{"Goose", "Go", false},
		{"Go2", "Go", false},
		{"Go_sdk", "Go", false},
		{"２도커", "도커", false},
	} {
		if got := matchesTopic(strings.ToLower(tc.body), strings.ToLower(tc.topic)); got != tc.want {
			t.Errorf("matchesTopic(%q, %q) = %t, want %t", tc.body, tc.topic, got, tc.want)
		}
	}
}

func TestResearchGateReplaysSuccessfulAndFailedLookups(t *testing.T) {
	for _, success := range []bool{true, false} {
		t.Run(map[bool]string{true: "read", false: "failed"}[success], func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "turn.jsonl")
			j, err := openJournal(file)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := j.close(); err != nil {
					t.Error(err)
				}
			})
			q := Request{Workspace: t.TempDir(), Loop: LoopRequest{Version: 1, Reads: 8}, Research: true}
			run := Run{ID: "turn", State: Running, Request: q}
			if err := j.append(Event{Kind: "state", Run: &run}); err != nil {
				t.Fatal(err)
			}
			b := looprules.Brief{Kind: looprules.Change, Goal: "Build", ForWhom: "owner", DoneWhen: []string{"tested"}, Risky: true, PlanPage: "Build and check."}
			if err := appendLoopEventLocked(j, Event{Kind: "brief", Brief: &b}); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 3; i++ {
				if err := checkLoopLocked(j, registry.WriteGrant); err == nil {
					t.Fatal("opened before research")
				}
				call := provider.ToolCall{Name: "read_source", ID: "unique"}
				if err := reserveLookupLocked(j, call); err != nil {
					t.Fatal(err)
				}
				msg := provider.Message{Role: provider.ToolRole, ToolCallID: call.ID, IsError: !success, Content: `{"result":{"text":"Read this source.","final_url":"https://example.org/guide"}}`}
				if err := j.appendToolResult(call, &msg); err != nil {
					t.Fatal(err)
				}
				if success {
					break
				}
			}
			if err := j.close(); err != nil {
				t.Fatal(err)
			}
			j, err = openJournal(file)
			if err != nil {
				t.Fatal(err)
			}
			if err := checkLoopLocked(j, registry.ExecGrant); err != nil {
				t.Fatal(err)
			}
			if success {
				if j.index.loop.waiver != "" || remainingLookups(j) != 7 {
					t.Fatal("lost the successful read or cap")
				}
			} else if j.index.loop.waiver != looprules.FailedResearch || remainingLookups(j) != 0 {
				t.Fatal("missing failed-research waiver")
			}
		})
	}
}

func TestLoopResearchCitesDecodedPageBodyNotReceiptMetadata(t *testing.T) {
	file := filepath.Join(t.TempDir(), "turn.jsonl")
	j, err := openJournal(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.close(); err != nil {
			t.Error(err)
		}
	})
	run := Run{ID: "turn", State: Running, Request: Request{Workspace: t.TempDir(), Research: true, Loop: LoopRequest{Version: 1, Reads: 4}}}
	call := provider.ToolCall{Name: "read_source", ID: "s"}
	if err := j.append(Event{Kind: "state", Run: &run}); err != nil {
		t.Fatal(err)
	}
	if err := j.append(Event{Kind: "tool_started", ToolCall: &call}); err != nil {
		t.Fatal(err)
	}
	if err := reserveLookupLocked(j, call); err != nil {
		t.Fatal(err)
	}
	receipt := SourceRead{ToolCallID: call.ID}
	receipt.Result.Text = "한 줄\nfits <two>"
	receipt.Result.FinalURL = "https://example.org/metadata-only"
	if err := j.append(Event{Kind: "source_read", SourceRead: &receipt}); err != nil {
		t.Fatal(err)
	}
	body := j.run.Sequence
	out, err := receiptOutput(receipt)
	if err != nil {
		t.Fatal(err)
	}
	result := provider.Message{Role: provider.ToolRole, ToolCallID: call.ID, Content: out}
	if err := j.appendToolResult(call, &result); err != nil {
		t.Fatal(err)
	}
	seq := j.run.Sequence
	pos, start, end, err := researchQuote(j, seq, "줄\nfits <two>")
	if err != nil || pos != body || start != 2 || end != len([]rune(receipt.Result.Text)) {
		t.Fatalf("span %d %d:%d (%v)", pos, start, end, err)
	}
	pos, _, _, err = researchQuote(j, seq, "metadata-only")
	if err != nil || pos != 0 {
		t.Fatalf("metadata accepted as evidence: %d %v", pos, err)
	}
}
