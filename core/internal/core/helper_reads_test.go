package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/research"
	"github.com/bivlabs/biv/core/internal/tools"
)

const helperPage = "https://cups.example/shop"

func helperJournal(t *testing.T, dir string, run Run) *journal {
	t.Helper()
	j, err := openJournal(filepath.Join(dir, string(run.ID)+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.close(); err != nil {
			t.Error(err)
		}
	})
	if err := j.append(Event{Kind: "state", Run: &run}); err != nil {
		t.Fatal(err)
	}
	return j
}

func helperLead(t *testing.T, dir string, scale looprules.Scale, spent int) (*Engine, *journal) {
	t.Helper()
	q := Request{Workspace: dir, AllowWrite: true, Research: true, Loop: LoopRequest{Version: 1, Reads: 8}}
	q.Browser = &browser.Policy{Caller: "turn", Priority: "interactive", Modes: []string{"search", "fresh", "local"}, MaxReads: 24}
	j := helperJournal(t, dir, Run{ID: "lead", State: Running, Request: q})
	b := looprules.Brief{Kind: looprules.Change, Goal: "Build", ForWhom: "owner", DoneWhen: []string{"tested"},
		Scale: scale, PlanPage: "Build and check."}
	if err := appendLoopEventLocked(j, Event{Kind: "brief", Brief: &b}); err != nil {
		t.Fatal(err)
	}
	for i := range spent {
		if err := reserveLookupLocked(j, provider.ToolCall{Name: "read_source", ID: fmt.Sprint("lead-", i)}); err != nil {
			t.Fatal(err)
		}
	}
	return &Engine{runs: map[RunID]*activeRun{"lead": {journal: j}}}, j
}

func helperMembers(parent Request, n int) []Request {
	members := make([]Request, n)
	for i := range members {
		members[i] = parent
		members[i].Loop = LoopRequest{}
	}
	return members
}

func TestHelperReadsAreLentOnceAndNeverPassTheBudget(t *testing.T) {
	dir := t.TempDir()
	e, lead := helperLead(t, dir, looprules.NewProduct, 2)
	parent := lead.run
	members := helperMembers(parent.Request, 3)
	workspaceOnly := parent.Request
	workspaceOnly.Loop, workspaceOnly.Research = LoopRequest{}, false
	workspaceOnly.Browser = &browser.Policy{Caller: "turn", Priority: "interactive", Modes: []string{"local"}, MaxReads: 2}
	members = append(members, workspaceOnly)
	if err := helperLendReadsLocked(e, parent, members); err != nil {
		t.Fatal(err)
	}
	for i, m := range members {
		want := 5
		if i == 3 {
			want = 0
		}
		if m.ReadShare != want {
			t.Fatalf("member %d share %d, want %d", i, m.ReadShare, want)
		}
	}
	if left, attempts := remainingLookups(lead), lead.index.loop.attempts; left != 7 || attempts+left != 24 {
		t.Fatalf("lead has %d left after %d counted", left, attempts)
	}

	helper := helperJournal(t, dir, Run{ID: "helper", ParentRunID: "lead", State: Running, Request: members[0]})
	for i := range 2 {
		if err := reserveLookupLocked(helper, provider.ToolCall{Name: "search_web", ID: fmt.Sprint(i)}); err != nil {
			t.Fatalf("lookup %d refused: %v", i+1, err)
		}
	}
	fixed := &hostedSearch{offered: true, limit: 24, fixed: true}
	input := fixed.loopInput(helper)
	if input == nil || input.Limit != 3 || input.Reserve == nil {
		t.Fatalf("hosted search for the helper: %+v", input)
	}
	for i := range 3 {
		if err := input.Reserve("WebSearch"); err != nil {
			t.Fatalf("hosted lookup %d refused: %v", i+1, err)
		}
	}
	if err := input.Reserve("WebFetch"); !errors.Is(err, tools.ErrPermission) {
		t.Fatalf("lookup past the share: %v", err)
	}
	if err := reserveLookupLocked(helper, provider.ToolCall{Name: "read_source", ID: "over"}); !errors.Is(err, tools.ErrPermission) {
		t.Fatalf("tool lookup past the share: %v", err)
	}
	if open := (&hostedSearch{offered: true, limit: 24}).loopInput(helper); open != nil {
		t.Fatalf("hosted search offered with no reads left: %+v", open)
	}

	_, poor := helperLead(t, t.TempDir(), looprules.NewProduct, 22)
	poorEngine := &Engine{runs: map[RunID]*activeRun{"lead": {journal: poor}}}
	short := helperMembers(poor.run.Request, 3)
	if err := helperLendReadsLocked(poorEngine, poor.run, short); err != nil {
		t.Fatal(err)
	}
	for _, m := range short {
		if m.ReadShare != 0 || m.Research || m.Browser == nil || !slices.Equal(m.Browser.Modes, []string{"local"}) {
			t.Fatalf("member without a share: %+v %+v", m, m.Browser)
		}
	}
	if poor.index.loop.attempts != 22 {
		t.Fatalf("lent with nothing to lend: %d", poor.index.loop.attempts)
	}
}

func TestOnlyScaledLeadsAndHelpersLend(t *testing.T) {
	for _, scale := range []looprules.Scale{"", looprules.SmallChange} {
		e, lead := helperLead(t, t.TempDir(), scale, 0)
		members := helperMembers(lead.run.Request, 2)
		before := slices.Clone(members)
		if err := helperLendReadsLocked(e, lead.run, members); err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(members) != fmt.Sprint(before) || lead.index.loop.attempts != 0 {
			t.Fatalf("scale %q lent: %+v", scale, members)
		}
	}
	dir := t.TempDir()
	q := Request{Workspace: dir, Research: true, ReadShare: 6}
	helper := helperJournal(t, dir, Run{ID: "helper", ParentRunID: "lead", State: Running, Request: q})
	e := &Engine{runs: map[RunID]*activeRun{"helper": {journal: helper}}}
	children := []Request{{Workspace: dir, Research: true}}
	if err := helperLendReadsLocked(e, helper.run, children); err != nil {
		t.Fatal(err)
	}
	if children[0].ReadShare != 3 || remainingLookups(helper) != 3 {
		t.Fatalf("child share %d, helper left %d", children[0].ReadShare, remainingLookups(helper))
	}
}

func TestHelperPagesCountOnceForTheLead(t *testing.T) {
	dir := t.TempDir()
	e, lead := helperLead(t, dir, looprules.NewProduct, 0)
	members := helperMembers(lead.run.Request, 3)
	if err := helperLendReadsLocked(e, lead.run, members); err != nil {
		t.Fatal(err)
	}
	helper := helperJournal(t, dir, Run{ID: "helper", ParentRunID: "lead", State: Completed, Request: members[0]})
	e.runs["helper"] = &activeRun{journal: helper}
	pub := research.Publication{Title: "Cup shops", Date: "2026-11-02"}
	for _, ev := range []Event{
		{Kind: "research_read", ResearchRead: &ResearchRead{ResultSequence: 1, ToolCallID: "ok", Tool: "read_source", URLs: []string{helperPage}},
			ResearchSummary: &ResearchSummary{Count: 1, Hosts: []string{"cups.example"}, Publication: &pub}},
		{Kind: "research_read", ResearchRead: &ResearchRead{ResultSequence: 1, ToolCallID: "bad", Tool: "read_source", URLs: []string{"https://gone.example"}, Error: "failed"}},
	} {
		if err := helper.append(ev); err != nil {
			t.Fatal(err)
		}
	}
	counted := lead.index.loop.attempts
	for range 2 {
		if err := helperShareReadsLocked(e, lead, lead.run, "helper"); err != nil {
			t.Fatal(err)
		}
	}
	if l := lead.index.loop; l.attempts != counted || len(l.sources) != 1 || !l.sources[helperPage] || !l.read {
		t.Fatalf("lead after sharing: attempts %d (was %d), sources %v", l.attempts, counted, l.sources)
	}

	b, err := lastBriefLocked(lead)
	if err != nil {
		t.Fatal(err)
	}
	study := *b
	study.Study = &looprules.Study{References: []looprules.StudyReference{{Title: "Cup shops", URL: helperPage}},
		Design: looprules.StudyDesign{Choice: "One page shop", Why: "Few cups"}}
	for _, name := range []string{"one", "two", "three"} {
		study.Study.Cases = append(study.Study.Cases, looprules.StudyCase{Name: name, Takeaway: "sells cups", Source: helperPage})
	}
	if err := appendLoopEventLocked(lead, Event{Kind: "brief", Brief: &study}); err != nil {
		t.Fatal(err)
	}
	if req := researchRequirements(lead); !req.NeedsRead || req.NeedsStudy || len(req.StudyUnread) != 0 {
		t.Fatalf("study resting on one shared page: %+v", req)
	}
	more := Event{Kind: "research_read", ResearchRead: &ResearchRead{ResultSequence: 1, ToolCallID: "more", Tool: "read_source", URLs: []string{helperPage + "/more"}},
		ResearchSummary: &ResearchSummary{Count: 1, Hosts: []string{"cups.example"}}}
	if err := helper.append(more); err != nil {
		t.Fatal(err)
	}
	if err := helperShareReadsLocked(e, lead, lead.run, "helper"); err != nil {
		t.Fatal(err)
	}
	if req := researchRequirements(lead); req.NeedsRead || req.NeedsStudy || len(req.StudyUnread) != 0 {
		t.Fatalf("study citing a shared page: %+v", req)
	}

	if err := researchNoticeLocked(lead); err != nil {
		t.Fatal(err)
	}
	final, err := lead.appendLocked(Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "From " + helperPage + " and https://gone.example."}})
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	for sequence := uint64(1); sequence <= final.Sequence; sequence++ {
		ev, err := lead.eventLocked(sequence)
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, ev)
		if ev.Kind == "research_notice" && ev.ResearchSummary.Count != 2 {
			t.Fatalf("notice counts %d sources", ev.ResearchSummary.Count)
		}
	}
	claims := researchClaims(events, final.Sequence)
	if len(claims) != 2 || claims[0].Status != "supported" || claims[0].Read == nil || claims[0].Read.Date != pub.Date ||
		claims[1].Status != "unsupported" {
		t.Fatalf("claims %+v", claims)
	}
	if seq, _, _, err := researchQuote(lead, claims[0].Read.Sequence, "cups"); err != nil || seq != 0 {
		t.Fatalf("quote of a shared page: %d %v", seq, err)
	}
}

func TestOldJournalsReadAsBefore(t *testing.T) {
	var old Event
	if err := json.Unmarshal([]byte(`{"sequence":1,"run_id":"h","kind":"state","run":{"id":"h","parent_run_id":"lead","request":{"research":true,"max_tasks":0}}}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.ReadsLent != 0 || old.Run.Request.ReadShare != 0 || old.Run.ScaledHelpers != nil {
		t.Fatalf("old event: %+v", old)
	}
	dir := t.TempDir()
	_, lead := helperLead(t, dir, looprules.NewProduct, 1)
	child := Run{ID: "child", ParentRunID: "lead", State: Running, Request: helperMembers(lead.run.Request, 1)[0]}
	if err := lead.append(Event{Kind: "task_spawned", TaskResult: &TaskResult{Run: child}}); err != nil {
		t.Fatal(err)
	}
	live := remainingLookups(lead)
	reopened, err := openJournal(lead.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reopened.close(); err != nil {
			t.Error(err)
		}
	}()
	if got := remainingLookups(reopened); got != live || got != 23 {
		t.Fatalf("replayed %d left, live %d", got, live)
	}
	helper := helperJournal(t, dir, child)
	if err := helper.append(Event{Kind: "research_attempt", ToolCall: &provider.ToolCall{Name: "read_source", ID: "x"}}); err != nil {
		t.Fatal(err)
	}
	if helper.index.loop.attempts != 0 {
		t.Fatalf("old helper keeps a tally: %d", helper.index.loop.attempts)
	}
}

func TestReadShareIsOnlyLentByAdmission(t *testing.T) {
	q := Request{RequestID: "share", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture", Prompt: "work",
		Mode: "work", Workspace: t.TempDir(), MaxTokens: 100, MaxTurns: 2, Timeout: 10, ReadShare: 3}
	if _, err := ParseRequest(q); !errors.Is(err, ErrInvalid) {
		t.Fatalf("submitted share: %v", err)
	}
}
