package core_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

func goalGraphEngine(t *testing.T, lead func(provider.Input) provider.Turn,
	node func(context.Context, string, provider.Input) (provider.Turn, error)) *core.Engine {
	t.Helper()
	adapter := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "lead-hold" {
			return lead(in), nil
		}
		name, _, _ := strings.Cut(in.Messages[0].Content, "\n")
		return node(ctx, name, in)
	}}
	engine, err := newTestEngine(t, t.Context(), fixtureConfig(t, core.Config{Directory: t.TempDir(), PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t),
		Credentials: credentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter, provider.Anthropic: adapter},
		ModelConcurrency: core.ModelConcurrency{Total: 16, PerWorkspace: 16, PerAuthRoute: 16}}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	return engine
}

func startGoalLead(t *testing.T, engine *core.Engine, configure func(*core.GoalSpec)) core.Goal {
	t.Helper()
	input := request(t)
	input.Prompt, input.Mode, input.Timeout = "lead-hold", "plan", 600
	input.MaxTurns, input.MaxTasks, input.TaskTurns = 8, 8, 16
	input.Instructions, input.Evidence = "Build within the agreed plan.", &evidence.Scope{Paths: []string{"."}}
	spec := goalSpec(t, engine, input)
	spec.Grants.Write = true
	spec.Limits.Runs, spec.Limits.ModelCalls = 16, 64
	if configure != nil {
		configure(&spec)
	}
	admitted, err := engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	directory, err := os.MkdirTemp("/tmp", "goal-graph-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	if err := engine.StartGoals(filepath.Join(directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	return changeGoal(t, engine, *admitted.Goal, "resume")
}

func graphLead(t *testing.T, graph core.GraphRequest) func(provider.Input) provider.Turn {
	t.Helper()
	body, err := json.Marshal(graph)
	if err != nil {
		t.Fatal(err)
	}
	return func(in provider.Input) provider.Turn {
		if len(in.Messages) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "graph", Name: "task_graph", Arguments: body}}}
		}
		return provider.Turn{Text: "led"}
	}
}

func goalNode(id, mode string, write bool, after ...string) core.GraphNode {
	return core.GraphNode{Task: core.TaskRequest{RequestID: id, Prompt: id, Mode: mode, AllowWrite: write,
		MaxTurns: 2, Timeout: 60}, After: after}
}

func leadRun(t *testing.T, engine *core.Engine) core.Run {
	t.Helper()
	for _, run := range engine.List() {
		if run.ParentRunID == "" && run.Request.Goal != nil && run.Request.Mode == "plan" {
			return run
		}
	}
	t.Fatal("the goal has no lead run")
	return core.Run{}
}

func goalGraph(t *testing.T, engine *core.Engine) (core.Event, core.GraphView) {
	t.Helper()
	lead := leadRun(t, engine)
	receipt := runEvent(t, engine, lead.ID, func(e core.Event) bool { return e.Kind == "graph_submitted" })
	view, err := engine.Graph(t.Context(), lead.ID, receipt.Graph.ID)
	if err != nil {
		t.Fatal(err)
	}
	return receipt, view
}

func graphUntil(t *testing.T, engine *core.Engine, receipt core.Event, condition func(core.GraphView) bool) core.GraphView {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for {
		_, _, changed, err := engine.Snapshot(receipt.RunID, 0)
		if err != nil {
			t.Fatal(err)
		}
		view, err := engine.Graph(ctx, receipt.RunID, receipt.Graph.ID)
		if err != nil {
			t.Fatal(err)
		}
		if condition(view) {
			return view
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("graph did not reach the expected state: %+v", view)
		}
	}
}

func countNodes(view core.GraphView, state core.GraphState) int {
	count := 0
	for _, node := range view.Nodes {
		if node.State == state {
			count++
		}
	}
	return count
}

func nodeRun(t *testing.T, engine *core.Engine, view core.GraphView, id string) core.Run {
	t.Helper()
	for _, node := range view.Nodes {
		if node.ID == id {
			run, _, err := engine.Status(node.RunID)
			if err != nil {
				t.Fatal(err)
			}
			return run
		}
	}
	t.Fatalf("graph has no node %s", id)
	return core.Run{}
}

func baselines(t *testing.T, engine *core.Engine, id core.RunID) []*evidence.Observation {
	t.Helper()
	var found []*evidence.Observation
	for _, event := range runEvents(t, engine, id) {
		if event.Kind == "workspace_baseline" {
			found = append(found, event.Workspace)
		}
	}
	return found
}

func observes(observation *evidence.Observation, path string) bool {
	return slices.ContainsFunc(observation.Entries, func(entry evidence.Entry) bool { return entry.Path == path })
}

func changedPaths(review *core.ReviewRecord) []string {
	var paths []string
	for _, change := range review.Diff.Changes {
		paths = append(paths, change.Path)
	}
	slices.Sort(paths)
	return paths
}

func writeOnce(_ context.Context, name string, in provider.Input) (provider.Turn, error) {
	if !slices.ContainsFunc(in.Messages, func(m provider.Message) bool { return m.Role == provider.ToolRole }) {
		args, err := json.Marshal(map[string]string{"path": name + ".txt", "content": name})
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: args}}}, err
	}
	return provider.Turn{Text: "built " + name}, nil
}

func TestAGoalLeadSubmitsAndReadsAGraphThroughItsTools(t *testing.T) {
	var mu sync.Mutex
	var offered []string
	var status *core.GraphView
	graph := core.GraphRequest{RequestID: "batch-1", Nodes: []core.GraphNode{
		goalNode("scan", "plan", false), goalNode("find", "plan", false)}}
	body, err := json.Marshal(graph)
	if err != nil {
		t.Fatal(err)
	}
	lead := func(in provider.Input) provider.Turn {
		mu.Lock()
		defer mu.Unlock()
		if len(in.Messages) == 1 {
			for _, tool := range in.Tools {
				offered = append(offered, tool.Name)
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "graph", Name: "task_graph", Arguments: body}}}
		}
		graphID := ""
		for _, message := range in.Messages {
			if message.Role != provider.ToolRole {
				continue
			}
			var receipt core.Event
			var view core.GraphView
			switch {
			case json.Unmarshal([]byte(message.Content), &receipt) == nil && receipt.Kind == "graph_submitted" && receipt.Graph != nil:
				graphID = receipt.Graph.ID
			case json.Unmarshal([]byte(message.Content), &view) == nil && view.ID != "" && len(view.Nodes) == 2:
				status = &view
			}
		}
		if graphID != "" && status == nil {
			args, _ := json.Marshal(map[string]string{"id": graphID})
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "status", Name: "task_graph_status", Arguments: args}}}
		}
		return provider.Turn{Text: "led"}
	}
	engine := goalGraphEngine(t, lead, func(_ context.Context, name string, _ provider.Input) (provider.Turn, error) {
		return provider.Turn{Text: name + " read"}, nil
	})
	goal := startGoalLead(t, engine, nil)
	waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(offered, "task_graph") || !slices.Contains(offered, "task_graph_status") {
		t.Fatalf("the goal's lead was not offered the graph tools: %v", offered)
	}
	if status == nil || status.Nodes[0].ID != "scan" || status.Nodes[1].ID != "find" {
		t.Fatalf("task_graph_status did not return the lead's graph: %+v", status)
	}
	receipt, _ := goalGraph(t, engine)
	if view := graphTerminal(t, engine, receipt); view.State != core.GraphCompleted || view.ParentRunID != leadRun(t, engine).ID {
		t.Fatalf("the lead's graph did not complete under the lead: %+v", view)
	}
}

func TestGoalGraphNodesTakeTheLeadsDelegatedGrants(t *testing.T) {
	for _, tc := range []struct {
		name     string
		write    bool
		exec     bool
		admitted bool
		memory   bool
	}{{"within the goal's grants", true, false, true, false}, {"write not granted", false, false, false, false},
		{"exec beyond the goal's grants", true, true, false, false},
		{"internal reflection grant is not delegated", true, false, false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			build := goalNode("build", "work", true)
			build.Task.AllowExec, build.Task.ModelSlot, build.Task.Batch = tc.exec, "build", 2
			build.Task.AllowMemoryWrite = tc.memory
			build.Task.Role, build.Task.Context, build.Task.Instructions = "engine", "Shared names: Gate.", "Add the gate."
			look := goalNode("look", "plan", false)
			look.Task.ModelSlot = "light"
			graph := core.GraphRequest{RequestID: "grants", Nodes: []core.GraphNode{build, look}}
			engine := goalGraphEngine(t, graphLead(t, graph), func(_ context.Context, name string, _ provider.Input) (provider.Turn, error) {
				return provider.Turn{Text: name + " done"}, nil
			})
			if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{
				{Name: "build", Primary: modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-build"}, SwitchAt: 20, StopAt: 3},
				{Name: "light", Primary: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-light"}, SwitchAt: 20, StopAt: 3}}); err != nil {
				t.Fatal(err)
			}
			goal := startGoalLead(t, engine, func(spec *core.GoalSpec) {
				spec.Grants.Write, spec.ModelSlots = tc.write, []string{"build", "light"}
				if tc.memory {
					spec.Grants.MemoryWrite, spec.Template.MemoryScope = true, "workspace"
					spec.Template.AllowMemoryWrite = false
				}
			})
			waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
			lead := leadRun(t, engine)
			if !tc.admitted {
				for _, run := range engine.List() {
					if run.ParentRunID != "" {
						t.Fatalf("a node beyond the goal's grants was admitted: %+v", run.Request)
					}
				}
				for _, event := range runEvents(t, engine, lead.ID) {
					if event.Kind == "graph_submitted" {
						t.Fatal("a graph beyond the goal's grants was recorded")
					}
				}
				return
			}
			receipt, _ := goalGraph(t, engine)
			view := graphTerminal(t, engine, receipt)
			if view.State != core.GraphCompleted {
				t.Fatalf("the graph did not complete: %+v", view)
			}
			child := nodeRun(t, engine, view, "build")
			if child.Request.Mode != "work" || !child.Request.AllowWrite || child.Request.AllowExec ||
				child.Request.Evidence == nil || !slices.Equal(child.Request.Evidence.Paths, []string{"."}) ||
				child.Request.Instructions != "Build within the agreed plan." || lead.Request.Instructions == child.Request.Instructions {
				t.Fatalf("the Work node did not take the lead's delegated grants: %+v", child.Request)
			}
			if child.Request.ModelSlot != "build" || child.Request.Model != "claude-build" || child.Request.ModelChoice == nil ||
				child.TaskRequest == nil || child.TaskRequest.Batch != 2 || child.TaskRequest.Role != "engine" {
				t.Fatalf("the Work node lost its slot, batch or role: %+v %+v", child.Request, child.TaskRequest)
			}
			if look := nodeRun(t, engine, view, "look"); look.Request.AllowWrite || look.Request.Evidence != nil ||
				look.Request.ModelSlot != "light" || look.Request.Model != "gpt-light" {
				t.Fatalf("the read node did not stay read-only on its slot: %+v", look.Request)
			}
		})
	}
}

func TestAGoalGraphLayerPassesThePlanLimitLines(t *testing.T) {
	for _, tc := range []struct {
		name                string
		primary, fallback   float64
		reset               bool
		model, reason       string
		heldPastItsDeadline bool
		cancelled           bool
	}{{"stop line", 99, 99, true, "claude-light", "primary", true, false},
		{"switch line", 90, 50, false, "gpt-light", "primary_low", false, false},
		{"stop line cancelled", 99, 99, false, "", "", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			started, release := make(chan string, 4), make(chan struct{})
			var mu sync.Mutex
			models := map[string]string{}
			first, second := goalNode("first", "plan", false), goalNode("second", "plan", false, "first")
			first.Task.ModelSlot, second.Task.ModelSlot = "light", "light"
			second.Task.Timeout = 2
			graph := core.GraphRequest{RequestID: "layers", Nodes: []core.GraphNode{first, second}}
			engine := goalGraphEngine(t, graphLead(t, graph), func(ctx context.Context, name string, in provider.Input) (provider.Turn, error) {
				mu.Lock()
				models[name] = in.Model
				mu.Unlock()
				started <- name
				if name == "first" {
					select {
					case <-release:
					case <-ctx.Done():
						return provider.Turn{}, ctx.Err()
					}
				}
				return provider.Turn{Text: name + " done"}, nil
			})
			if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{{Name: "light",
				Primary:  modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-light"},
				Fallback: &modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-light"},
				SwitchAt: 20, StopAt: 3}}); err != nil {
				t.Fatal(err)
			}
			goal := startGoalLead(t, engine, func(spec *core.GoalSpec) { spec.ModelSlots = []string{"light"} })
			if got := graphStarted(t, started); got != "first" {
				t.Fatalf("the second layer started first: %s", got)
			}
			receipt, view := goalGraph(t, engine)
			admittedDeadline := *nodeRun(t, engine, view, "second").DeadlineAt
			var reset *time.Time
			if tc.reset {
				at := time.Now().Add(2 * time.Second).UTC()
				reset = &at
			}
			for _, route := range []struct {
				name string
				used float64
			}{{"anthropic", tc.primary}, {"openai", tc.fallback}} {
				if err := engine.Quota.Record(quota.Status{Provider: route.name, Auth: "oauth", ObservedAt: time.Now().UTC(),
					Source: "query", Windows: []quota.Window{{Name: "five_hour", UsedPercent: route.used, ResetAt: reset}}}); err != nil {
					t.Fatal(err)
				}
			}
			close(release)
			if tc.heldPastItsDeadline {
				held := graphUntil(t, engine, receipt, func(v core.GraphView) bool { return v.Nodes[1].PlanWait != nil })
				node := held.Nodes[1]
				if node.State != core.GraphWaiting || node.PlanWait.Slot != "light" || node.PlanWait.StopAt != 3 ||
					(node.PlanWait.ResetAt == nil) == tc.reset || !strings.Contains(node.Reason, "stop line") {
					t.Fatalf("the held layer does not name its stop: %+v", node)
				}
			}
			if tc.cancelled {
				if _, err := engine.CancelGraph(t.Context(), receipt.RunID, receipt.Graph.ID); err != nil {
					t.Fatal(err)
				}
				if layer := graphTerminal(t, engine, receipt).Nodes[1]; layer.State != core.GraphCancelled || layer.PlanWait != nil || layer.SlotWait != nil {
					t.Fatalf("a layer cancelled at its stop line still shows a wait: %+v", layer)
				}
				var ended *core.GraphProgress
				for _, event := range runEvents(t, engine, receipt.RunID) {
					if p := event.GraphProgress; event.Kind == "graph_progress" && p != nil && p.NodeID == "second" && p.State == core.GraphCancelled {
						ended = p
					}
				}
				if ended == nil || ended.PlanWait != nil || ended.SlotWait != nil {
					t.Fatalf("the cancelled layer's progress record still carries a wait: %+v", ended)
				}
				return
			}
			final := graphTerminal(t, engine, receipt)
			if final.State != core.GraphCompleted || graphStarted(t, started) != "second" {
				t.Fatalf("the held layer failed or never started: %+v", final)
			}
			run := nodeRun(t, engine, final, "second")
			mu.Lock()
			model := models["second"]
			mu.Unlock()
			if model != tc.model || run.Request.Model != tc.model || run.Request.ModelChoice == nil ||
				run.Request.ModelChoice.Reason != tc.reason || final.Nodes[1].PlanWait != nil {
				t.Fatalf("the layer started on %s (%+v), want %s by %s", model, run.Request.ModelChoice, tc.model, tc.reason)
			}
			if tc.heldPastItsDeadline && (run.DeadlineAt == nil || !run.DeadlineAt.After(admittedDeadline)) {
				t.Fatalf("the held node's deadline was consumed while it waited: %v, admitted %v", run.DeadlineAt, admittedDeadline)
			}
			waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
		})
	}
}

func TestAGoalGraphLayerWaitsForASignIn(t *testing.T) {
	for _, ending := range []string{"signed in", "cancelled"} {
		t.Run(ending, func(t *testing.T) {
			started, release := make(chan string, 4), make(chan struct{})
			var mu sync.Mutex
			models := map[string]string{}
			first, second := goalNode("first", "plan", false), goalNode("second", "plan", false, "first")
			first.Task.ModelSlot, second.Task.ModelSlot = "light", "light"
			second.Task.Timeout = 2
			graph := core.GraphRequest{RequestID: "layers", Nodes: []core.GraphNode{first, second}}
			node := func(ctx context.Context, name string, in provider.Input) (provider.Turn, error) {
				mu.Lock()
				models[name] = in.Model
				mu.Unlock()
				started <- name
				if name == "first" {
					select {
					case <-release:
					case <-ctx.Done():
						return provider.Turn{}, ctx.Err()
					}
				}
				return provider.Turn{Text: name + " done"}, nil
			}
			engine := goalGraphEngine(t, graphLead(t, graph), node)
			claude := func(err error) claudeCode {
				return claudeCode{backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
					name, _, _ := strings.Cut(in.Messages[0].Content, "\n")
					return node(ctx, name, in)
				}}, claudeLogin(err)}
			}
			engine.SetOAuthBackend(provider.Anthropic, claude(nil))
			if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{{Name: "light",
				Primary: modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-light"}, SwitchAt: 20, StopAt: 3}}); err != nil {
				t.Fatal(err)
			}
			goal := startGoalLead(t, engine, func(spec *core.GoalSpec) { spec.ModelSlots = []string{"light"} })
			if got := graphStarted(t, started); got != "first" {
				t.Fatalf("the second layer started first: %s", got)
			}
			receipt, view := goalGraph(t, engine)
			admittedDeadline := *nodeRun(t, engine, view, "second").DeadlineAt
			engine.SetOAuthBackend(provider.Anthropic, claude(provider.ErrCredentials))
			close(release)
			held := graphUntil(t, engine, receipt, func(v core.GraphView) bool {
				return strings.HasPrefix(v.Nodes[1].Reason, core.ErrSlotUnavailable.Error())
			})
			want := []core.SlotRouteOff{{Role: "primary", Provider: "anthropic", Auth: "oauth", Model: "claude-light", Reason: "claude_code_signed_out"}}
			waiting := held.Nodes[1]
			if wait := waiting.SlotWait; waiting.State != core.GraphWaiting || waiting.PlanWait != nil ||
				!strings.Contains(waiting.Reason, "claude_code_signed_out") || wait == nil || wait.Slot != "light" ||
				wait.CheckedAt.IsZero() || !slices.Equal(wait.Routes, want) {
				t.Fatalf("the held layer does not name the missing sign-in: %+v %+v", waiting, waiting.SlotWait)
			}
			progress := func(match func(*core.GraphProgress) bool) *core.GraphProgress {
				t.Helper()
				for _, event := range runEvents(t, engine, receipt.RunID) {
					if p := event.GraphProgress; event.Kind == "graph_progress" && p != nil && p.NodeID == "second" && match(p) {
						return p
					}
				}
				t.Fatal("the second layer has no such progress record")
				return nil
			}
			if p := progress(func(p *core.GraphProgress) bool { return p.State == core.GraphWaiting && p.Reason == waiting.Reason }); p.SlotWait == nil ||
				p.SlotWait.Slot != "light" || !p.SlotWait.CheckedAt.Equal(waiting.SlotWait.CheckedAt) || !slices.Equal(p.SlotWait.Routes, want) {
				t.Fatalf("the waiting layer's progress record does not carry slot_wait: %+v", p.SlotWait)
			}
			if ending == "cancelled" {
				if _, err := engine.CancelGraph(t.Context(), receipt.RunID, receipt.Graph.ID); err != nil {
					t.Fatal(err)
				}
				if layer := graphTerminal(t, engine, receipt).Nodes[1]; layer.State != core.GraphCancelled || layer.SlotWait != nil || layer.PlanWait != nil {
					t.Fatalf("a layer cancelled while it waited still shows a wait: %+v", layer)
				}
				if p := progress(func(p *core.GraphProgress) bool { return p.State == core.GraphCancelled }); p.SlotWait != nil || p.PlanWait != nil {
					t.Fatalf("the cancelled layer's progress record still carries a wait: %+v %+v", p.SlotWait, p.PlanWait)
				}
				return
			}
			checked := make(chan struct{}, 4)
			for range 2 {
				probe := claude(nil)
				probe.login = func(context.Context) (string, error) {
					select {
					case checked <- struct{}{}:
					default:
					}
					return "", provider.ErrCredentials
				}
				engine.SetOAuthBackend(provider.Anthropic, probe)
				select {
				case <-checked:
				case <-time.After(5 * time.Second):
					t.Fatal("turning the route over did not have the held layer's sign-in checked again")
				}
			}
			engine.SetOAuthBackend(provider.Anthropic, claude(nil))
			final := graphTerminal(t, engine, receipt)
			if final.State != core.GraphCompleted || graphStarted(t, started) != "second" || final.Nodes[1].SlotWait != nil {
				t.Fatalf("the held layer failed or never started: %+v", final)
			}
			if p := progress(func(p *core.GraphProgress) bool { return p.State == core.GraphRunning }); p.SlotWait != nil {
				t.Fatalf("the running layer's progress record still carries slot_wait: %+v", p.SlotWait)
			}
			run := nodeRun(t, engine, final, "second")
			mu.Lock()
			model := models["second"]
			mu.Unlock()
			if model != "claude-light" || run.Request.Model != "claude-light" || run.DeadlineAt == nil || !run.DeadlineAt.After(admittedDeadline) {
				t.Fatalf("the layer started on %s by %+v with deadline %v, admitted %v", model, run.Request.ModelChoice, run.DeadlineAt, admittedDeadline)
			}
			waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
		})
	}
}

func TestAGoalGraphOverlapsReadNodesUpToItsCap(t *testing.T) {
	for _, tc := range []struct {
		name  string
		limit int
		nodes int
	}{{"default", 0, 5}, {"configured", 2, 4}} {
		t.Run(tc.name, func(t *testing.T) {
			started := make(chan string, 8)
			releases := map[string]chan struct{}{}
			var nodes []core.GraphNode
			for i := range tc.nodes {
				name := "read" + string(rune('a'+i))
				releases[name] = make(chan struct{})
				nodes = append(nodes, goalNode(name, "plan", false))
			}
			graph := core.GraphRequest{RequestID: "reads", Nodes: nodes}
			engine := goalGraphEngine(t, graphLead(t, graph), func(ctx context.Context, name string, _ provider.Input) (provider.Turn, error) {
				started <- name
				select {
				case <-releases[name]:
				case <-ctx.Done():
					return provider.Turn{}, ctx.Err()
				}
				return provider.Turn{Text: name + " read"}, nil
			})
			goal := startGoalLead(t, engine, func(spec *core.GoalSpec) { spec.Limits.GraphReads = tc.limit })
			want := tc.limit
			if want == 0 {
				want = core.DefaultGraphReads
			}
			var running []string
			for range want {
				running = append(running, graphStarted(t, started))
			}
			_, view := goalGraph(t, engine)
			if countNodes(view, core.GraphRunning) != want || countNodes(view, core.GraphWaiting) != tc.nodes-want {
				t.Fatalf("read nodes did not overlap up to %d: %+v", want, view.Nodes)
			}
			close(releases[running[0]])
			next := graphStarted(t, started)
			if slices.Contains(running, next) {
				t.Fatalf("a released node started again: %s", next)
			}
			receipt, _ := goalGraph(t, engine)
			view = graphUntil(t, engine, receipt, func(v core.GraphView) bool { return countNodes(v, core.GraphCompleted) == 1 })
			if countNodes(view, core.GraphRunning) != want {
				t.Fatalf("an ended read node did not make room for exactly one more: %+v", view.Nodes)
			}
			for name, release := range releases {
				if name != running[0] {
					close(release)
				}
			}
			if view := graphTerminal(t, engine, receipt); view.State != core.GraphCompleted {
				t.Fatalf("the read graph did not complete: %+v", view)
			}
			waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
		})
	}
}

func TestAGoalGraphWriterStillWaitsForAnotherWriter(t *testing.T) {
	started := make(chan string, 4)
	releases := map[string]chan struct{}{"w1": make(chan struct{}), "w2": make(chan struct{}), "look": make(chan struct{})}
	graph := core.GraphRequest{RequestID: "writers", Nodes: []core.GraphNode{
		goalNode("w1", "work", true), goalNode("w2", "work", true), goalNode("look", "plan", false)}}
	engine := goalGraphEngine(t, graphLead(t, graph), func(ctx context.Context, name string, _ provider.Input) (provider.Turn, error) {
		started <- name
		select {
		case <-releases[name]:
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
		return provider.Turn{Text: name + " done"}, nil
	})
	goal := startGoalLead(t, engine, nil)
	first := map[string]bool{graphStarted(t, started): true, graphStarted(t, started): true}
	if !first["w1"] || !first["look"] {
		t.Fatalf("the first writer and the read node did not start together: %v", first)
	}
	receipt, view := goalGraph(t, engine)
	if view.Nodes[1].State != core.GraphWaiting {
		t.Fatalf("the second writer overlapped the first: %+v", view.Nodes)
	}
	close(releases["w1"])
	if got := graphStarted(t, started); got != "w2" {
		t.Fatalf("the second writer did not follow the first: %s", got)
	}
	close(releases["w2"])
	close(releases["look"])
	if view := graphTerminal(t, engine, receipt); view.State != core.GraphCompleted {
		t.Fatalf("the writer graph did not complete: %+v", view)
	}
	waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
}

func TestAGoalGraphReviewBaselineCoversEveryBuildNode(t *testing.T) {
	graph := core.GraphRequest{RequestID: "builds", Nodes: []core.GraphNode{
		goalNode("late", "work", true, "early"), goalNode("early", "work", true)}}
	engine := goalGraphEngine(t, graphLead(t, graph), writeOnce)
	goal := startGoalLead(t, engine, nil)
	waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
	receipt, _ := goalGraph(t, engine)
	view := graphTerminal(t, engine, receipt)
	if view.State != core.GraphCompleted {
		t.Fatalf("the Work graph did not complete: %+v", view)
	}
	late, early := nodeRun(t, engine, view, "late"), nodeRun(t, engine, view, "early")
	if late.CreatedAt.After(early.CreatedAt) {
		t.Fatal("the node listed first was not created first")
	}
	lateBase, earlyBase := baselines(t, engine, late.ID), baselines(t, engine, early.ID)
	if len(lateBase) != 1 || len(earlyBase) != 1 || lateBase[0].SHA256 != earlyBase[0].SHA256 || observes(lateBase[0], "early.txt") {
		t.Fatalf("the Work nodes do not share one admission baseline: %+v %+v", lateBase, earlyBase)
	}
	event, err := engine.Review(t.Context(), late.ID, core.ReviewRequest{RequestID: "graph-review"})
	if err != nil {
		t.Fatal(err)
	}
	if paths := changedPaths(event.Review); !slices.Equal(paths, []string{"early.txt", "late.txt"}) {
		t.Fatalf("the review does not cover every Work node: %v", paths)
	}
}

func TestAGoalRelayWithoutAGraphKeepsEachBuildChildsBaseline(t *testing.T) {
	spawn := func(id string) provider.Turn {
		args, _ := json.Marshal(core.TaskRequest{RequestID: id, Prompt: id, Mode: "work", AllowWrite: true, MaxTurns: 2, Timeout: 60})
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "spawn-" + id, Name: "task_spawn", Arguments: args}}}
	}
	wait := func(result string) provider.Turn {
		var run core.Run
		if json.Unmarshal([]byte(result), &run) != nil {
			return provider.Turn{Text: "unreadable spawn"}
		}
		args, _ := json.Marshal(map[string]core.RunID{"id": run.ID})
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "wait-" + string(run.ID), Name: "task_wait", Arguments: args}}}
	}
	lead := func(in provider.Input) provider.Turn {
		var results []string
		for _, message := range in.Messages {
			if message.Role == provider.ToolRole {
				results = append(results, message.Content)
			}
		}
		switch len(results) {
		case 0:
			return spawn("a")
		case 1:
			return wait(results[0])
		case 2:
			return spawn("b")
		case 3:
			return wait(results[2])
		}
		return provider.Turn{Text: "led"}
	}
	engine := goalGraphEngine(t, lead, writeOnce)
	goal := startGoalLead(t, engine, nil)
	waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
	children := map[string]core.Run{}
	for _, run := range engine.List() {
		if run.TaskRequest != nil {
			children[run.TaskRequest.RequestID] = run
		}
	}
	a, b := children["a"], children["b"]
	if a.State != core.Completed || b.State != core.Completed {
		t.Fatalf("the Work children did not complete: %+v %+v", a, b)
	}
	aBase, bBase := baselines(t, engine, a.ID), baselines(t, engine, b.ID)
	if len(aBase) != 1 || len(bBase) != 1 || observes(aBase[0], "a.txt") || !observes(bBase[0], "a.txt") {
		t.Fatalf("a spawned child's baseline was not taken when it started: %+v %+v", aBase, bBase)
	}
	event, err := engine.Review(t.Context(), a.ID, core.ReviewRequest{RequestID: "relay-review"})
	if err != nil {
		t.Fatal(err)
	}
	if paths := changedPaths(event.Review); !slices.Equal(paths, []string{"a.txt", "b.txt"}) {
		t.Fatalf("the first child's review does not cover the relay: %v", paths)
	}
}
