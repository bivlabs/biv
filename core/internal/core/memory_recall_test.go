package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func projected(view memoryView) []string {
	var names []string
	for _, entry := range view.projection.Entries {
		names = append(names, entry.ID)
	}
	slices.Sort(names)
	return names
}

func TestRecallRelatedLoadsOnlyAdoptedMatchingRecords(t *testing.T) {
	f := newBundleFixture(t)
	f.adopt(t, "decision", "decision-deploy-release", "workspace", "Deploys use make release.", "배포는 이제 make release야")
	f.adopt(t, "fact", "fact-tests-cgo", "workspace", "Tests need CGO_ENABLED=0.", "테스트는 CGO_ENABLED=0")

	run, event := f.owner(t, "배포는 가끔 재시도하면 되더라")
	expectStatus(t, f.decide(t, proposed("add", "lesson", "lesson-deploy-retry", "workspace", "inferred",
		"Retries of a deploy sometimes help.", pointAt(run, event, "재시도하면 되더라"))), "held", "")

	host := f.adopt(t, "fact", "fact-deploy-host", "workspace", "The deploy host is alpha.", "배포 호스트는 alpha야")
	agentRun, _ := f.said(t, "agent says: The deploy host is beta.", nil)
	reply := runEvent(t, f.engine, agentRun, func(e core.Event) bool { return e.Message != nil && e.Message.Role == provider.Assistant })
	revise := proposed("revise", "fact", "fact-deploy-host", "workspace", "observed", "The deploy host is beta.",
		pointAt(agentRun, reply, "The deploy host is beta"))
	revise.ExpectedRevision = host.Revision
	expectStatus(t, f.decide(t, revise), "unresolved", "")

	old := f.adopt(t, "decision", "decision-deploy-old", "workspace", "Deploys use make deploy.", "배포는 make deploy로 해")
	forget, forgetEvent := f.owner(t, "예전 배포 방식은 잊어")
	retract := proposed("retract", "decision", "decision-deploy-old", "workspace", "explicit", "",
		pointAt(forget, forgetEvent, "예전 배포 방식은 잊어"))
	retract.ExpectedRevision = old.Revision
	expectStatus(t, f.decide(t, retract), "adopted", "")

	today, todayEvent := f.owner(t, "오늘까지는 배포 동결이야")
	expectStatus(t, f.decide(t, memory.ExtractionChange{Op: "add", Type: "fact", Name: "fact-deploy-freeze",
		Scope: "workspace", Kind: "explicit", Content: "Deploys are frozen.", Reason: "A freeze", Until: "오늘까지",
		Sources: []memory.ExtractionSource{pointAt(today, todayEvent, "오늘까지는 배포 동결이야")}}), "adopted", "")
	f.offset.Store(int64(48 * time.Hour))

	view := f.memoryRun(t, func(r *core.Request) { r.MemoryQuery = "deploy" })
	if got := projected(view); !slices.Equal(got, []string{"decision-deploy-release"}) {
		t.Fatalf("projected %v: %+v", got, view.projection.Excluded)
	}
	for id, reason := range map[string]string{"lesson-deploy-retry": "held", "fact-deploy-host": "unresolved",
		"decision-deploy-old": "retracted", "fact-deploy-freeze": "expired", "fact-tests-cgo": "not_matched"} {
		if got := excludedFor(view.projection.Excluded, id); got != reason {
			t.Fatalf("%s excluded as %q, want %q", id, got, reason)
		}
	}
	if s := view.projection.Related; s == nil || s.Strategy != memory.RelatedStrategy || s.Query != "deploy" ||
		strings.Contains(view.system, "make deploy") || strings.Contains(view.system, "CGO_ENABLED") {
		t.Fatalf("related selection or prompt: %+v\n%s", s, view.system)
	}

	korean := f.memoryRun(t, func(r *core.Request) { r.Prompt = "배포 어케 해" })
	if got := projected(korean); !slices.Equal(got, []string{"decision-deploy-release"}) || korean.projection.Related.Query != "배포 어케 해" {
		t.Fatalf("the prompt did not select by the owner's words: %v %+v", got, korean.projection.Related)
	}
}

func TestRecallSubtaskLoadsItsBriefing(t *testing.T) {
	f := newRecordFixture(t)
	adopt := func(kind, name, content, said string) {
		run, event := f.owner(t, said)
		expectStatus(t, f.decide(t, proposed("add", kind, name, "workspace", "explicit", content, pointAt(run, event, said))), "adopted", "")
	}
	adopt("decision", "decision-deploy-release", "Deploys use make release.", "배포는 make release로 해")
	adopt("fact", "fact-tests-cgo", "Tests need CGO_ENABLED=0.", "테스트는 CGO_ENABLED=0")
	adopt("boundary", "boundary-no-push", "푸시하지 마", "푸시하지 마")
	run, event := f.owner(t, "가끔은 재시도가 통하더라")
	expectStatus(t, f.decide(t, proposed("add", "lesson", "lesson-retry", "workspace", "inferred",
		"Retries sometimes work.", pointAt(run, event, "재시도가 통하더라"))), "held", "")

	parent := f.submit(t, func(r *core.Request) {
		r.Prompt, r.MemoryScope, r.MaxTasks, r.MaxTurns = "hold", "workspace", 1, 4
	})
	child := func(id string, records ...core.TaskMemoryRecord) (core.Run, error) {
		return f.engine.Delegate(t.Context(), parent.ID, core.TaskRequest{RequestID: id, Prompt: "deploy the fixture",
			MaxTurns: 1, MaxTokens: 100, Timeout: 10, MemoryRecords: records})
	}
	for name, records := range map[string][]core.TaskMemoryRecord{
		"unknown":   {{Scope: "workspace", ID: "decision-missing"}},
		"bundle":    {{Scope: "workspace", ID: "boundary-no-push"}},
		"held":      {{Scope: "workspace", ID: "lesson-retry"}},
		"scope":     {{Scope: "user", ID: "decision-deploy-release"}},
		"duplicate": {{Scope: "workspace", ID: "fact-tests-cgo"}, {Scope: "workspace", ID: "fact-tests-cgo"}},
	} {
		if _, err := child("refused-"+name, records...); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("%s briefing was not refused: %v", name, err)
		}
	}
	briefed, err := child("briefed", core.TaskMemoryRecord{Scope: "workspace", ID: "fact-tests-cgo"})
	if err != nil {
		t.Fatal(err)
	}
	view := viewRun(t, f.engine, briefed.ID)
	close(f.release)
	if got := projected(view); !slices.Equal(got, []string{"fact-tests-cgo"}) ||
		excludedFor(view.projection.Excluded, "decision-deploy-release") != "subtask" ||
		view.projection.Related.Named != 1 || !slices.Equal(view.loaded(), []string{"boundary-no-push"}) {
		t.Fatalf("child memory: %v %+v %v", got, view.projection, view.loaded())
	}
}

func gateFixture(t *testing.T) *recordFixture {
	t.Helper()
	f := &recordFixture{workspace: request(t).Workspace, release: make(chan struct{})}
	f.engine = goalFixtureEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.reply != "" {
			reply := f.reply
			f.reply = ""
			return provider.Turn{Text: reply}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	return f
}

func gateLines(t *testing.T, text string) ([]map[string]any, string) {
	t.Helper()
	var lines []map[string]any
	var plain []string
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n")[1:] {
		var fields map[string]any
		if json.Unmarshal([]byte(line), &fields) != nil {
			plain = append(plain, line)
			continue
		}
		lines = append(lines, fields)
	}
	return lines, strings.Join(plain, "\n")
}

func TestGateRecallLeadsWithTheGoalIntentAndAddsTheNewerWordLine(t *testing.T) {
	f := gateFixture(t)
	adopt := func(kind, name, scope, content, said string) {
		run, event := f.owner(t, said)
		expectStatus(t, f.decide(t, proposed("add", kind, name, scope, "explicit", content, pointAt(run, event, said))), "adopted", "")
	}
	adopt("boundary", "boundary-photos-files", "user", "Photos 파일은 지우지 마", "Photos 파일은 지우지 마")
	adopt("boundary", "boundary-no-push", "workspace", "푸시하지 마", "푸시하지 마")
	adopt("intent", "intent-memory-scope", "workspace", "Biv memory is designed for Biv alone.", "사푀르 독립으로 바라봐줘")
	input := request(t)
	input.Workspace = f.workspace
	admitted, err := f.engine.CreateGoal(t.Context(), goalSpec(t, f.engine, input))
	if err != nil {
		t.Fatal(err)
	}
	gate := core.GateRequest{Point: "plan_agreement", Workspace: f.workspace, MemoryScope: "all", GoalID: admitted.GoalID}
	pinned, err := f.engine.GateRecall(t.Context(), gate)
	if err != nil {
		t.Fatal(err)
	}
	lines, plain := gateLines(t, pinned.Text)
	parts := []string{}
	for _, line := range lines {
		parts = append(parts, line["part"].(string))
	}
	if !slices.Equal(parts, []string{"task_intent", "project_intent", "boundary", "boundary"}) ||
		lines[0]["in_prefix"] != true || lines[0]["original"] != nil || lines[0]["definition"] == nil ||
		lines[1]["quote"] != "사푀르 독립으로 바라봐줘" || !pinned.TaskIntent.InPrefix || len(pinned.Boundaries) != 2 {
		t.Fatalf("goal gate:\n%s", pinned.Text)
	}
	if strings.Count(pinned.Text, core.GateNewerWordWins) != 1 || plain != strings.TrimSuffix(core.GateNewerWordWins, "\n") ||
		!pinned.NewerWordWins || !strings.HasPrefix(pinned.Text, "Decision-point memory (gate plan_agreement;") {
		t.Fatalf("the newer-word line is not there once:\n%s", pinned.Text)
	}

	plainRun := f.submit(t, func(r *core.Request) { r.Prompt, r.MemoryScope = "work", "all" })
	if final := completed(t, f.engine, plainRun.ID); final.State != core.Completed {
		t.Fatal(final.Error)
	}
	gate.RunID = plainRun.ID
	unpinned, err := f.engine.GateRecall(t.Context(), gate)
	if err != nil {
		t.Fatal(err)
	}
	lines, _ = gateLines(t, unpinned.Text)
	if unpinned.TaskIntent.InPrefix || lines[0]["original"] != "Check the fixture" || lines[0]["in_prefix"] != nil ||
		lines[1]["in_prefix"] != true || lines[1]["quote"] != nil {
		t.Fatalf("a run without the pinned intent got no original, or its bundle's intent was repeated:\n%s", unpinned.Text)
	}

	gate.GoalID, gate.RunID = "", ""
	project, err := f.engine.GateRecall(t.Context(), gate)
	if err != nil || project.TaskIntent != nil || !strings.Contains(project.Text, `"part":"project_intent"`) {
		t.Fatalf("project gate: %+v %v", project, err)
	}
	if _, err := f.engine.GateRecall(t.Context(), core.GateRequest{Point: "whenever", Workspace: f.workspace, MemoryScope: "all"}); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("an unknown gate point was accepted: %v", err)
	}

	fresh := gateFixture(t)
	empty, err := fresh.engine.GateRecall(t.Context(), core.GateRequest{Point: "acceptance", Workspace: fresh.workspace, MemoryScope: "all"})
	if err != nil || empty.Text != "" {
		t.Fatalf("nothing to restate produced text: %+v %v", empty, err)
	}
	f2 := gateFixture(t)
	run, event := f2.owner(t, "사푀르 독립으로 바라봐줘")
	expectStatus(t, f2.decide(t, proposed("add", "intent", "intent-memory-scope", "workspace", "explicit",
		"Biv memory is designed for Biv alone.", pointAt(run, event, "사푀르 독립으로 바라봐줘"))), "adopted", "")
	run, event = f2.owner(t, "푸시하지 마")
	expectStatus(t, f2.decide(t, proposed("add", "boundary", "boundary-no-push", "workspace", "explicit",
		"푸시하지 마", pointAt(run, event, "푸시하지 마"))), "adopted", "")
	newer, err := f2.engine.GateRecall(t.Context(), core.GateRequest{Point: "scope_check", Workspace: f2.workspace, MemoryScope: "workspace"})
	if err != nil || newer.NewerWordWins || strings.Contains(newer.Text, core.GateNewerWordWins) || len(newer.Boundaries) != 1 {
		t.Fatalf("a boundary newer than the intent got the newer-word line: %+v %v", newer, err)
	}
}

func TestSearchConversationsFiltersAndForgets(t *testing.T) {
	f := newRecordFixture(t)
	said, saidEvent := f.owner(t, "스테이징 서버 주소는 10.0.3.7이야")
	fact := expectStatus(t, f.decide(t, proposed("add", "fact", "fact-staging-host", "workspace", "explicit",
		"The staging server is 10.0.3.7.", pointAt(said, saidEvent, "스테이징 서버 주소는 10.0.3.7이야"))), "adopted", "")
	if _, err := f.engine.Forget(t.Context(), core.ForgetRequest{Key: fact.Entry.Key, RequestID: "forget-host",
		ExpectedRevision: fact.Entry.Revision}); err != nil {
		t.Fatal(err)
	}
	old, oldEvent := f.owner(t, "예전 서버 주소 메모는 스테이징2야")
	retired := expectStatus(t, f.decide(t, proposed("add", "fact", "fact-old-host", "workspace", "explicit",
		"The old server note says staging2.", pointAt(old, oldEvent, "예전 서버 주소 메모는 스테이징2야"))), "adopted", "")
	retract := proposed("retract", "fact", "fact-old-host", "workspace", "explicit", "", pointAt(old, oldEvent, "예전 서버 주소 메모는 스테이징2야"))
	retract.ExpectedRevision = retired.Entry.Revision
	expectStatus(t, f.decide(t, retract), "adopted", "")
	notes, _ := f.said(t, "deploy notes: the 서버 uses make release", nil)

	all := func(core.Run) bool { return true }
	result, err := f.engine.SearchConversations(t.Context(), core.ConversationQuery{Workspace: f.workspace, Query: "서버 주소"}, all)
	if err != nil {
		t.Fatal(err)
	}
	for _, match := range result.Matches {
		if match.RunID == said || strings.Contains(match.Excerpt, "10.0.3.7") {
			t.Fatalf("a forgotten record's source came back: %+v", match)
		}
	}
	if !slices.ContainsFunc(result.Matches, func(m core.ConversationMatch) bool { return m.RunID == old }) {
		t.Fatalf("a retraction that was not a forget hid its source: %+v", result)
	}
	noted, err := f.engine.SearchConversations(t.Context(), core.ConversationQuery{Workspace: f.workspace, Query: "make release"}, all)
	if err != nil || len(noted.Matches) == 0 || noted.Matches[0].RunID != notes || noted.Matches[0].Sequence == 0 ||
		!strings.Contains(noted.Matches[0].Excerpt, "make release") {
		t.Fatalf("raw search: %+v %v", noted, err)
	}
	notesRun, _, err := f.engine.Status(notes)
	if err != nil {
		t.Fatal(err)
	}
	session, err := f.engine.SearchConversations(t.Context(), core.ConversationQuery{Workspace: f.workspace,
		SessionID: notesRun.SessionID, Query: "release"}, all)
	if err != nil || len(session.Matches) == 0 || slices.ContainsFunc(session.Matches, func(m core.ConversationMatch) bool { return m.RunID != notes }) {
		t.Fatalf("session filter: %+v %v", session, err)
	}
	hidden, err := f.engine.SearchConversations(t.Context(), core.ConversationQuery{Workspace: f.workspace, Query: "release"},
		func(run core.Run) bool { return run.ID != notes })
	if err != nil || len(hidden.Matches) != 0 {
		t.Fatalf("the caller's filter was ignored: %+v %v", hidden, err)
	}
	if _, err := f.engine.SearchConversations(t.Context(), core.ConversationQuery{Workspace: "relative", Query: "x"}, all); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("a relative workspace was accepted: %v", err)
	}
}

func TestConversationSearchAgentClientSeesOnlyItsOwnRuns(t *testing.T) {
	f := &recordFixture{workspace: request(t).Workspace, release: make(chan struct{})}
	f.engine = budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "search conversations" && len(in.Messages) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "search", Name: "conversation_search",
				Arguments: json.RawMessage(`{"query":"release train"}`)}}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	f.said(t, "owner talk about the release train", nil)
	agentOwn := f.submit(t, func(r *core.Request) { r.Prompt, r.ClientID = "agent talk about the release train", "agent-a" })
	completed(t, f.engine, agentOwn.ID)
	search := func(mutate func(*core.Request)) core.ConversationSearch {
		t.Helper()
		run := f.submit(t, func(r *core.Request) {
			r.Prompt, r.MemoryScope, r.MaxTurns = "search conversations", "workspace", 2
			mutate(r)
		})
		final := completed(t, f.engine, run.ID)
		if final.State != core.Completed {
			t.Fatalf("search run ended %s: %s", final.State, final.Error)
		}
		result := runEvent(t, f.engine, run.ID, func(e core.Event) bool {
			return e.Message != nil && e.Message.Role == provider.ToolRole
		})
		var found core.ConversationSearch
		if err := json.Unmarshal([]byte(result.Message.Content), &found); err != nil {
			t.Fatalf("tool result %q: %v", result.Message.Content, err)
		}
		return found
	}
	agent := search(func(r *core.Request) { r.AgentClient, r.ClientID = true, "agent-a" })
	if len(agent.Matches) != 1 || agent.Matches[0].RunID != agentOwn.ID {
		t.Fatalf("an agent client searched beyond its own runs: %+v", agent.Matches)
	}
	owner := search(func(*core.Request) {})
	if len(owner.Matches) < 2 {
		t.Fatalf("the owner's search missed runs: %+v", owner.Matches)
	}
}
