package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/provider"
)

type detourLead struct {
	mu       sync.Mutex
	mode     string
	engine   *core.Engine
	inputs   [][]provider.Message
	started  chan struct{}
	release  chan struct{}
	start    sync.Once
	released sync.Once
}

func newDetourLead(mode string) *detourLead {
	return &detourLead{mode: mode, started: make(chan struct{}), release: make(chan struct{})}
}

func (l *detourLead) reporter() string {
	if l.mode == "status" {
		return "status-0"
	}
	return "wait"
}

func (l *detourLead) use(engine *core.Engine) *core.Engine {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.engine = engine
	return engine
}

func (l *detourLead) awaitEnd(receipt core.Event) {
	l.mu.Lock()
	engine := l.engine
	l.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for {
		_, _, changed, err := engine.Snapshot(receipt.RunID, 0)
		if err != nil {
			return
		}
		view, err := engine.Graph(ctx, receipt.RunID, receipt.Graph.ID)
		if err != nil || view.State != core.GraphRunning && view.State != core.GraphWaiting {
			return
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return
		}
	}
}

func (l *detourLead) turn(in provider.Input) provider.Turn {
	l.mu.Lock()
	l.inputs = append(l.inputs, slices.Clone(in.Messages))
	l.mu.Unlock()
	var results []provider.Message
	for _, message := range in.Messages {
		if message.Role == provider.ToolRole {
			results = append(results, message)
		}
	}
	if len(results) == 0 {
		body, _ := json.Marshal(core.GraphRequest{RequestID: "batch", Nodes: []core.GraphNode{goalNode("scan", "plan", false)}})
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "graph", Name: "task_graph", Arguments: body}}}
	}
	var receipt core.Event
	if json.Unmarshal([]byte(results[0].Content), &receipt) != nil || receipt.Graph == nil {
		return provider.Turn{Text: "no graph receipt"}
	}
	call := func(id, name string, target any) provider.ToolCall {
		arguments, _ := json.Marshal(map[string]any{"id": target})
		return provider.ToolCall{ID: id, Name: name, Arguments: arguments}
	}
	var steps []provider.ToolCall
	switch l.mode {
	case "cancel":
		steps = append(steps, call("cancel", "task_graph_cancel", receipt.Graph.ID))
		fallthrough
	case "wait":
		steps = append(steps, call("wait", "task_wait", receipt.Graph.Nodes[0].RunID))
	case "status":
		steps = append(steps, call("status-0", "task_graph_status", receipt.Graph.ID))
	}
	steps = append(steps, call("status-1", "task_graph_status", receipt.Graph.ID), call("status-2", "task_graph_status", receipt.Graph.ID))
	step := len(results) - 1
	if step >= len(steps) {
		return provider.Turn{Text: "led"}
	}
	switch steps[step].ID {
	case "cancel":
		<-l.started
	case "wait":
		l.released.Do(func() { close(l.release) })
	case "status-0":
		l.released.Do(func() { close(l.release) })
		l.awaitEnd(receipt)
	}
	return provider.Turn{ToolCalls: []provider.ToolCall{steps[step]}}
}

func (l *detourLead) requests() [][]provider.Message {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.inputs)
}

func (l *detourLead) node(state core.GraphState) func(context.Context, string, provider.Input) (provider.Turn, error) {
	return func(ctx context.Context, name string, _ provider.Input) (provider.Turn, error) {
		l.start.Do(func() { close(l.started) })
		<-l.release
		switch state {
		case core.GraphFailed:
			return provider.Turn{}, errors.New(name + " broke")
		case core.GraphCancelled:
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}
		return provider.Turn{Text: name + " read"}, nil
	}
}

func runGates(t *testing.T, engine *core.Engine, id core.RunID) []core.Event {
	t.Helper()
	var gates []core.Event
	for _, event := range runEvents(t, engine, id) {
		if event.Kind == "memory_gate" {
			gates = append(gates, event)
		}
	}
	return gates
}

func toolResult(t *testing.T, engine *core.Engine, id core.RunID, call string) core.Event {
	t.Helper()
	return runEvent(t, engine, id, func(e core.Event) bool {
		return e.Kind == "message" && e.Message.Role == provider.ToolRole && e.Message.ToolCallID == call
	})
}

func TestADetourReturnRestatesOnceWhenTheLeadWaitsForItsGraph(t *testing.T) {
	for _, c := range []struct {
		mode  string
		state core.GraphState
	}{{"wait", core.GraphCompleted}, {"wait", core.GraphFailed}, {"cancel", core.GraphCancelled}, {"status", core.GraphCompleted}} {
		state := c.state
		t.Run(c.mode+"-"+string(state), func(t *testing.T) {
			lead := newDetourLead(c.mode)
			engine := lead.use(goalGraphEngine(t, lead.turn, lead.node(state)))
			goal := startGoalLead(t, engine, func(spec *core.GoalSpec) { spec.Template.MemoryScope = "all" })
			waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
			run := leadRun(t, engine)
			receipt, view := goalGraph(t, engine)
			if view.State != state {
				t.Fatalf("the graph ended %s, want %s", view.State, state)
			}
			if state == core.GraphCancelled {
				var cancelled core.GraphView
				if err := json.Unmarshal([]byte(toolResult(t, engine, run.ID, "cancel").Message.Content), &cancelled); err != nil ||
					cancelled.State != core.GraphRunning && cancelled.State != core.GraphWaiting {
					t.Fatalf("the cancellation result already reported the end: %+v %v", cancelled, err)
				}
			}

			gates := runGates(t, engine, run.ID)
			if len(gates) != 1 {
				t.Fatalf("the lead journaled %d restatements", len(gates))
			}
			gate := gates[0]
			if gate.Gate == nil || gate.Gate.Point != "detour_return" || gate.Gate.Text != "" || gate.Gate.TaskIntent == nil ||
				!gate.Gate.TaskIntent.InPrefix {
				t.Fatalf("gate record: %+v", gate.Gate)
			}
			if gate.GraphProgress == nil || gate.GraphProgress.GraphID != receipt.Graph.ID || gate.GraphProgress.State != state {
				t.Fatalf("the restatement does not cite the graph's end: %+v", gate.GraphProgress)
			}
			text := gate.Message.Content
			if !strings.HasPrefix(text, "Decision-point memory (gate detour_return;") || !strings.Contains(text, `"part":"task_intent"`) ||
				strings.Contains(text, `"original"`) || !strings.Contains(text, `"definition"`) {
				t.Fatalf("restatement:\n%s", text)
			}

			wait := toolResult(t, engine, run.ID, lead.reporter())
			if gate.Sequence < wait.Sequence {
				t.Fatalf("the restatement (%d) precedes the result that reports the end (%d)", gate.Sequence, wait.Sequence)
			}
			for _, event := range runEvents(t, engine, run.ID)[wait.Sequence : gate.Sequence-1] {
				if event.Message != nil {
					t.Fatalf("event %d (%s) came between the reporting result and the restatement", event.Sequence, event.Kind)
				}
			}

			sawStatus, returned := false, false
			for i, messages := range lead.requests() {
				restated := 0
				for j, message := range messages {
					if !gated(message) {
						continue
					}
					restated++
					if previous := messages[j-1]; previous.Role != provider.ToolRole || previous.ToolCallID != lead.reporter() {
						t.Fatalf("request %d: the restatement follows %+v", i+1, previous)
					}
				}
				waited := slices.ContainsFunc(messages, func(m provider.Message) bool { return m.ToolCallID == lead.reporter() })
				if restated != map[bool]int{false: 0, true: 1}[waited] {
					t.Fatalf("request %d carries %d restatements (waited %t)", i+1, restated, waited)
				}
				returned = returned || waited
				sawStatus = sawStatus || slices.ContainsFunc(messages, func(m provider.Message) bool { return m.ToolCallID == "status-2" })
			}
			if !returned || !sawStatus {
				t.Fatalf("the lead did not read its graph's end and status twice (returned %t, status %t)", returned, sawStatus)
			}
		})
	}
}

func TestADetourReturnNeedsAGoalRunWithAMemoryScope(t *testing.T) {
	check := func(t *testing.T, engine *core.Engine, lead *detourLead, id core.RunID) {
		t.Helper()
		if gates := runGates(t, engine, id); len(gates) != 0 {
			t.Fatalf("the run journaled restatements: %+v", gates)
		}
		requests := lead.requests()
		for i, messages := range requests {
			if slices.ContainsFunc(messages, gated) {
				t.Fatalf("request %d carries a restatement", i+1)
			}
		}
		if !slices.ContainsFunc(requests[len(requests)-1], func(m provider.Message) bool { return m.ToolCallID == "status-2" }) {
			t.Fatal("the run did not read its graph's end")
		}
	}
	t.Run("goal without a memory scope", func(t *testing.T) {
		lead := newDetourLead("wait")
		engine := goalGraphEngine(t, lead.turn, lead.node(core.GraphCompleted))
		goal := startGoalLead(t, engine, nil)
		waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
		check(t, engine, lead, leadRun(t, engine).ID)
	})
	t.Run("client run outside goals", func(t *testing.T) {
		lead := newDetourLead("wait")
		engine := goalGraphEngine(t, lead.turn, lead.node(core.GraphCompleted))
		input := request(t)
		input.RequestID, input.Prompt, input.Mode, input.MemoryScope = "plain-lead", "lead-hold", "plan", "all"
		input.MaxTurns, input.MaxTasks, input.TaskTurns, input.Timeout = 8, 8, 16, 60
		record, err := engine.Intents.Apply(t.Context(), intents.Change{ID: "plain-intent", RequestID: "plain-intake",
			Workspace: input.Workspace, Document: json.RawMessage(`{"version":1,"original":{"text":"Read the fixture"},` +
				`"caller":{"kind":"agent","id":"fixture"},"definition":{"objective":"Read the fixture","scope":[],` +
				`"exclusions":[],"constraints":[],"criteria":[{"id":"read","text":"The fixture was read"}]}}`)})
		if err != nil {
			t.Fatal(err)
		}
		pin := record.Reference()
		input.Intent = &pin
		parsed, err := core.ParseRequest(input)
		if err != nil {
			t.Fatal(err)
		}
		run, err := engine.Submit(t.Context(), parsed)
		if err != nil {
			t.Fatal(err)
		}
		if final := completed(t, engine, run.ID); final.State != core.Completed || final.Request.Intent == nil {
			t.Fatalf("the run ended %s without its pinned intent: %s", final.State, final.Error)
		}
		check(t, engine, lead, run.ID)
	})
}

func TestADetourReturnIsNotASourceNorRecalled(t *testing.T) {
	f := newBundleFixture(t)
	f.adopt(t, "boundary", "boundary-no-push", "user", "푸시하지 마", "푸시하지 마")
	graph := `{"request_id":"batch","nodes":[{"task":{"request_id":"scan","prompt":"agent says: scanned","max_turns":1,` +
		`"max_tokens":100,"timeout_seconds":10}}]}`
	held := f.gateGoal(t, "scope_check", "call task_graph "+graph, func(*core.Request) {})
	id, ok := strings.CutPrefix(held.Reason, "gated ")
	if held.State != core.GoalHeld || !ok {
		t.Fatalf("the policy did not submit its lead: %+v", held)
	}
	lead := core.RunID(id)
	var gate core.Event
	for _, event := range runGates(t, f.engine, lead) {
		if event.Gate.Point == "detour_return" {
			if gate.Gate != nil {
				t.Fatal("the lead restated its graph's return twice")
			}
			gate = event
		}
	}
	if gate.Gate == nil || gate.GraphProgress == nil || gate.GraphProgress.State != core.GraphCompleted ||
		!strings.Contains(gate.Message.Content, "푸시하지 마") {
		t.Fatalf("the lead did not restate its graph's return: %+v", gate)
	}
	adopted := runEvent(t, f.engine, lead, func(e core.Event) bool { return e.Kind == "task_result" })
	if adopted.Sequence > gate.Sequence {
		t.Fatalf("the restatement (%d) precedes the adopted result (%d)", gate.Sequence, adopted.Sequence)
	}

	restatement := func(m core.ConversationMatch) bool { return m.RunID == lead && m.Sequence == gate.Sequence }
	if matches := searched(t, f.recordFixture, "Decision-point memory"); slices.ContainsFunc(matches, restatement) {
		t.Fatalf("raw search returned the restatement: %+v", matches)
	}
	call := func(tool string, arguments string) provider.Message {
		t.Helper()
		reader := f.submit(t, func(r *core.Request) {
			r.Prompt, r.MemoryScope, r.MaxTurns = "call "+tool+" "+arguments, "workspace", 2
		})
		if final := completed(t, f.engine, reader.ID); final.State != core.Completed {
			t.Fatalf("reader ended %s: %s", final.State, final.Error)
		}
		return *runEvent(t, f.engine, reader.ID, func(e core.Event) bool {
			return e.Message != nil && e.Message.Role == provider.ToolRole
		}).Message
	}
	found := call("conversation_search", `{"query":"Decision-point memory"}`)
	var search core.ConversationSearch
	if err := json.Unmarshal([]byte(found.Content), &search); found.IsError || err != nil || slices.ContainsFunc(search.Matches, restatement) {
		t.Fatalf("conversation_search returned the restatement: %+v %v", found, err)
	}
	exact := call("conversation_read", fmt.Sprintf(`{"run_id":%q,"sequence":%d}`, lead, gate.Sequence))
	if !exact.IsError || strings.Contains(exact.Content, "Decision-point") {
		t.Fatalf("conversation_read returned the restatement: %+v", exact)
	}
	item := expectStatus(t, f.decide(t, proposed("add", "fact", "fact-detour-echo", "workspace", "observed",
		"Decision-point memory restates the owner's records.", pointAt(lead, gate, "Decision-point memory"))),
		"rejected", "source_unavailable")
	if !strings.Contains(item.Detail, "a memory restatement is not a source") {
		t.Fatalf("rejection detail: %+v", item)
	}
}
