package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
)

func scopedNode(id string, scope ...string) core.GraphNode {
	node := goalNode(id, "work", true)
	node.Task.WriteScope = scope
	return node
}

func scopeParent(t *testing.T) (*core.Engine, core.Run) {
	t.Helper()
	engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "work" {
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}
		return provider.Turn{Text: "done"}, nil
	}}, core.ModelConcurrency{Total: 4, PerWorkspace: 4, PerAuthRoute: 4})
	input := request(t)
	input.AllowWrite, input.MaxTasks, input.TaskTurns, input.Timeout = true, 8, 16, 120
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	return engine, parent
}

func TestGraphWriteScopesAreNormalizedAndRefused(t *testing.T) {
	engine, parent := scopeParent(t)
	reader := scopedNode("reader", "a")
	reader.Task.AllowWrite, reader.Task.Mode = false, "plan"
	delegating := scopedNode("delegating", "a")
	delegating.Task.AllowDelegate = true
	for name, node := range map[string]core.GraphNode{
		"absolute": scopedNode("n", "/etc"), "escaping": scopedNode("n", "a/../../x"), "empty-entry": scopedNode("n", " "),
		"empty-list": scopedNode("n", []string{}...), "no-write": reader, "delegating": delegating,
	} {
		if name == "empty-list" {
			node.Task.WriteScope = []string{}
		}
		if _, err := engine.SubmitGraph(t.Context(), parent.ID, core.GraphRequest{RequestID: name, Nodes: []core.GraphNode{node}}); !errors.Is(err, core.ErrInvalid) || !strings.Contains(err.Error(), "write_scope") {
			t.Fatalf("%s write scope was admitted: %v", name, err)
		}
	}
	direct := scopedNode("direct", "a").Task
	child, err := engine.Delegate(t.Context(), parent.ID, direct)
	if err != nil || child.TaskRequest == nil || !slices.Equal(child.TaskRequest.WriteScope, []string{"a"}) {
		t.Fatalf("a direct task lost its write scope: %+v %v", child, err)
	}
	completed(t, engine, child.ID)
	direct.RequestID = "team-direct"
	team, err := engine.DelegateTeam(t.Context(), parent.ID, core.TeamRequest{RequestID: "team", Tasks: []core.TaskRequest{direct}})
	if err != nil || len(team.Members) != 1 || team.Members[0].TaskRequest == nil ||
		!slices.Equal(team.Members[0].TaskRequest.WriteScope, []string{"a"}) {
		t.Fatalf("a team task lost its write scope: %+v %v", team, err)
	}
	completed(t, engine, team.Members[0].ID)
	receipt, err := engine.SubmitGraph(t.Context(), parent.ID, core.GraphRequest{RequestID: "normalized",
		Nodes: []core.GraphNode{scopedNode("n", "./src//core/", "src/core/a.go", "docs")}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"docs", "src/core"}
	run, _, err := engine.Status(receipt.Graph.Nodes[0].RunID)
	if err != nil || !slices.Equal(receipt.Graph.Request.Nodes[0].Task.WriteScope, want) ||
		run.TaskRequest == nil || !slices.Equal(run.TaskRequest.WriteScope, want) {
		t.Fatalf("the scope was not normalized: %q %+v %v", receipt.Graph.Request.Nodes[0].Task.WriteScope, run.TaskRequest, err)
	}
	if view := graphTerminal(t, engine, receipt); view.State != core.GraphCompleted {
		t.Fatalf("the scoped graph did not complete: %+v", view)
	}
}

func TestGraphRefusesOverlappingWriteScopesWithoutADependency(t *testing.T) {
	engine, parent := scopeParent(t)
	for name, nodes := range map[string][]core.GraphNode{
		"nested":    {scopedNode("a", "src"), scopedNode("b", "src/core")},
		"same-case": {scopedNode("a", "Src"), scopedNode("b", "src")},
		"whole":     {scopedNode("a", "."), scopedNode("b", "docs")},
	} {
		if _, err := engine.SubmitGraph(t.Context(), parent.ID, core.GraphRequest{RequestID: name, Nodes: nodes}); !errors.Is(err, core.ErrInvalid) || !strings.Contains(err.Error(), "overlapping write scopes") {
			t.Fatalf("%s overlapping scopes were admitted: %v", name, err)
		}
	}
	last := scopedNode("c", "src/core")
	last.After = []string{"b"}
	receipt, err := engine.SubmitGraph(t.Context(), parent.ID, core.GraphRequest{RequestID: "chained", Nodes: []core.GraphNode{
		scopedNode("a", "src"), graphNode("b", "a"), last, scopedNode("d", "docs")}})
	if err != nil {
		t.Fatalf("an indirectly ordered overlap or a disjoint scope was refused: %v", err)
	}
	if view := graphTerminal(t, engine, receipt); view.State != core.GraphCompleted {
		t.Fatalf("the chained graph did not complete: %+v", view)
	}
}

func TestGoalGraphRunsDisjointScopedWritersAtOnce(t *testing.T) {
	started := make(chan string, 2)
	releases := map[string]chan struct{}{"w1": make(chan struct{}), "w2": make(chan struct{})}
	writes := map[string][]string{"w1": {"a/w1.txt", "b/w1-escape.txt"}, "w2": {"b/w2.txt"}}
	var mu sync.Mutex
	results := map[string]string{}
	graph := core.GraphRequest{RequestID: "disjoint", Nodes: []core.GraphNode{scopedNode("w1", "a"), scopedNode("w2", "b")}}
	engine := goalGraphEngine(t, graphLead(t, graph), func(ctx context.Context, name string, in provider.Input) (provider.Turn, error) {
		if len(in.Messages) > 1 {
			mu.Lock()
			for _, message := range in.Messages {
				if message.Role == provider.ToolRole {
					results[message.ToolCallID] = message.Content
				}
			}
			mu.Unlock()
			return provider.Turn{Text: name + " built"}, nil
		}
		started <- name
		select {
		case <-releases[name]:
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
		var calls []provider.ToolCall
		for _, path := range writes[name] {
			body, err := json.Marshal(map[string]string{"path": path, "content": name})
			if err != nil {
				return provider.Turn{}, err
			}
			calls = append(calls, provider.ToolCall{ID: path, Name: "write_file", Arguments: body})
		}
		return provider.Turn{ToolCalls: calls}, nil
	})
	goal := startGoalLead(t, engine, nil)
	workspace := goal.Spec.Template.Workspace
	for _, dir := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(workspace, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	both := map[string]bool{graphStarted(t, started): true, graphStarted(t, started): true}
	receipt, view := goalGraph(t, engine)
	if !both["w1"] || !both["w2"] || countNodes(view, core.GraphRunning) != 2 {
		t.Fatalf("disjoint writers did not run at once: %v %+v", both, view.Nodes)
	}
	close(releases["w1"])
	close(releases["w2"])
	if view := graphTerminal(t, engine, receipt); view.State != core.GraphCompleted {
		t.Fatalf("the scoped graph did not complete: %+v", view)
	}
	for _, path := range []string{"a/w1.txt", "b/w2.txt"} {
		if _, err := os.Stat(filepath.Join(workspace, path)); err != nil {
			t.Fatalf("an in-scope write is missing: %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(workspace, "b", "w1-escape.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an out-of-scope write landed: %v", err)
	}
	mu.Lock()
	refusal := results["b/w1-escape.txt"]
	mu.Unlock()
	if !strings.Contains(refusal, "outside this task's write scope") {
		t.Fatalf("the out-of-scope write was not refused clearly: %q", refusal)
	}
	waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
}

func twoGraphLead(t *testing.T, graphs ...core.GraphRequest) func(provider.Input) provider.Turn {
	t.Helper()
	var calls []provider.ToolCall
	for _, graph := range graphs {
		body, err := json.Marshal(graph)
		if err != nil {
			t.Fatal(err)
		}
		calls = append(calls, provider.ToolCall{ID: graph.RequestID, Name: "task_graph", Arguments: body})
	}
	return func(in provider.Input) provider.Turn {
		if len(in.Messages) == 1 {
			return provider.Turn{ToolCalls: calls}
		}
		return provider.Turn{Text: "led"}
	}
}

func TestGoalGraphSerializesOverlappingExecAndUnscopedWriters(t *testing.T) {
	exec := scopedNode("second", "b")
	exec.Task.AllowExec = true
	for name, second := range map[string]core.GraphNode{
		"overlapping": scopedNode("second", "a/sub"), "exec": exec, "unscoped": goalNode("second", "work", true),
	} {
		t.Run(name, func(t *testing.T) {
			started := make(chan string, 2)
			releases := map[string]chan struct{}{"first": make(chan struct{}), "second": make(chan struct{})}
			var running, overlaps atomic.Int32
			lead := twoGraphLead(t, core.GraphRequest{RequestID: "g1", Nodes: []core.GraphNode{scopedNode("first", "a")}},
				core.GraphRequest{RequestID: "g2", Nodes: []core.GraphNode{second}})
			engine := goalGraphEngine(t, lead, func(ctx context.Context, name string, _ provider.Input) (provider.Turn, error) {
				if running.Add(1) > 1 {
					overlaps.Add(1)
				}
				started <- name
				select {
				case <-releases[name]:
				case <-ctx.Done():
				}
				running.Add(-1)
				return provider.Turn{Text: name + " built"}, ctx.Err()
			})
			goal := startGoalLead(t, engine, func(spec *core.GoalSpec) { spec.Grants.Exec = true })
			first := graphStarted(t, started)
			close(releases[first])
			next := graphStarted(t, started)
			if next == first {
				t.Fatalf("%s started twice", first)
			}
			close(releases[next])
			waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
			if overlaps.Load() != 0 {
				t.Fatalf("%s writers overlapped", name)
			}
		})
	}
}

func TestAGoalGraphExecNodeRunsItsCommandWithoutADecision(t *testing.T) {
	node := scopedNode("maker", "a")
	node.Task.AllowExec, node.Task.MaxTurns = true, 3
	var mu sync.Mutex
	results := map[string]string{}
	engine := goalGraphEngine(t, graphLead(t, core.GraphRequest{RequestID: "exec", Nodes: []core.GraphNode{node}}),
		func(_ context.Context, _ string, in provider.Input) (provider.Turn, error) {
			tools := 0
			for _, message := range in.Messages {
				if message.Role == provider.ToolRole {
					tools++
					mu.Lock()
					results[message.ToolCallID] = message.Content
					mu.Unlock()
				}
			}
			switch tools {
			case 0:
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "command", Name: "run_command",
					Arguments: json.RawMessage(`{"argv":["/bin/sh","-c","mkdir -p a && printf one > a/one.txt"],"timeout_seconds":5}`)}}}, nil
			case 1:
				return provider.Turn{ToolCalls: []provider.ToolCall{
					{ID: "nested", Name: "write_file", Arguments: json.RawMessage(`{"path":"a/deep/two.txt","content":"two"}`)},
					{ID: "escape", Name: "write_file", Arguments: json.RawMessage(`{"path":"b/escape.txt","content":"x"}`)}}}, nil
			default:
				return provider.Turn{Text: "built"}, nil
			}
		})
	goal := startGoalLead(t, engine, func(spec *core.GoalSpec) { spec.Grants.Exec = true })
	waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
	receipt, _ := goalGraph(t, engine)
	view := graphTerminal(t, engine, receipt)
	if view.State != core.GraphCompleted {
		t.Fatalf("the exec node's graph did not complete: %+v", view)
	}
	child := nodeRun(t, engine, view, "maker")
	for _, event := range runEvents(t, engine, child.ID) {
		if event.Kind == "approval_requested" {
			t.Fatalf("the exec-granted node held its command for a decision: %+v", event.Approval)
		}
	}
	workspace := child.Request.Workspace
	for path, want := range map[string]string{"a/one.txt": "one", "a/deep/two.txt": "two"} {
		if data, err := os.ReadFile(filepath.Join(workspace, path)); err != nil || string(data) != want {
			t.Fatalf("%s was not made: %q %v", path, data, err)
		}
	}
	if _, err := os.Stat(filepath.Join(workspace, "b")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a write outside the scope made a folder: %v", err)
	}
	mu.Lock()
	refusal := results["escape"]
	mu.Unlock()
	if !strings.Contains(refusal, "outside this task's write scope") {
		t.Fatalf("the out-of-scope write was not refused clearly: %q", refusal)
	}
}

func TestGoalGraphCapsScopedWritersAtGraphWrites(t *testing.T) {
	engine := goalGraphEngine(t, func(provider.Input) provider.Turn { return provider.Turn{Text: "led"} },
		func(context.Context, string, provider.Input) (provider.Turn, error) {
			return provider.Turn{Text: "built"}, nil
		})
	input := request(t)
	spec := goalSpec(t, engine, input)
	spec.Limits.GraphWrites = 9
	if _, err := engine.CreateGoal(t.Context(), spec); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("graph_writes 9 was admitted: %v", err)
	}
	for _, tc := range []struct {
		name  string
		limit int
		want  int
	}{{"default", 0, core.DefaultGraphWrites}, {"configured", 3, 3}} {
		t.Run(tc.name, func(t *testing.T) {
			started := make(chan string, 3)
			releases := map[string]chan struct{}{"wa": make(chan struct{}), "wb": make(chan struct{}), "wc": make(chan struct{})}
			graph := core.GraphRequest{RequestID: "capped", Nodes: []core.GraphNode{
				scopedNode("wa", "a"), scopedNode("wb", "b"), scopedNode("wc", "c")}}
			engine := goalGraphEngine(t, graphLead(t, graph), func(ctx context.Context, name string, _ provider.Input) (provider.Turn, error) {
				started <- name
				select {
				case <-releases[name]:
				case <-ctx.Done():
				}
				return provider.Turn{Text: name + " built"}, ctx.Err()
			})
			goal := startGoalLead(t, engine, func(spec *core.GoalSpec) { spec.Limits.GraphWrites = tc.limit })
			var first []string
			for range tc.want {
				first = append(first, graphStarted(t, started))
			}
			receipt, view := goalGraph(t, engine)
			if countNodes(view, core.GraphRunning) != tc.want || countNodes(view, core.GraphWaiting) != 3-tc.want {
				t.Fatalf("writers did not run up to %d: %+v", tc.want, view.Nodes)
			}
			close(releases[first[0]])
			if tc.want < 3 {
				if last := graphStarted(t, started); slices.Contains(first, last) {
					t.Fatalf("a writer started twice: %s", last)
				}
			}
			for name, release := range releases {
				if name != first[0] {
					close(release)
				}
			}
			if view := graphTerminal(t, engine, receipt); view.State != core.GraphCompleted {
				t.Fatalf("the capped graph did not complete: %+v", view)
			}
			waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Operation == nil })
		})
	}
}

func TestGoalScopedGraphCheckIsUndecidableWhenTheTreeChanges(t *testing.T) {
	for _, tc := range []struct {
		prompt, outcome, binding string
		tree                     string
	}{
		{"scoped-check-same", "succeeded", "same_observed_state", core.CheckTreeUnchanged},
		{"scoped-check-artifact", "succeeded", "same_observed_state", core.CheckTreeUnchanged},
		{"scoped-check-document", "succeeded", "same_observed_state", core.CheckTreeUnchanged},
		{"scoped-check-change", "undecidable", core.CheckTreeUndecidable, core.CheckTreeUndecidable},
		{"scoped-check-plain", "succeeded", "same_observed_state", ""},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			nodes := []core.GraphNode{scopedNode("w1", "a"), scopedNode("w2", "b")}
			if tc.prompt == "scoped-check-plain" {
				nodes = []core.GraphNode{goalNode("w1", "work", true), goalNode("w2", "work", true)}
			}
			graph := core.GraphRequest{RequestID: "merged", Nodes: nodes}
			planned := tc.prompt == "scoped-check-artifact" || tc.prompt == "scoped-check-document"
			if planned {
				graph.EvidenceInputs = []string{"pkg/dependency"}
			}
			lead := graphLead(t, graph)
			engine, config := servedGoalEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				if strings.HasPrefix(in.Messages[0].Content, "scoped-check-") {
					if planned {
						found := false
						for _, tool := range in.Tools {
							if tool.Name != "task_graph" {
								continue
							}
							var schema struct {
								Properties map[string]json.RawMessage `json:"properties"`
							}
							if json.Unmarshal(tool.Parameters, &schema) == nil {
								found = len(schema.Properties["evidence_inputs"]) > 0
							}
						}
						if !found {
							return provider.Turn{}, fmt.Errorf("graph tool omitted its additional evidence input field")
						}
					}
					return lead(in), nil
				}
				if planned && in.Messages[0].Content == "w1" && len(in.Messages) == 1 {
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "doc", Name: "write_file", Arguments: json.RawMessage(`{"path":"a","content":"reviewed"}`)}}}, nil
				}
				return provider.Turn{Text: "built"}, nil
			}})
			input := request(t)
			input.Prompt, input.Mode, input.Timeout = tc.prompt, "plan", 600
			input.MaxTurns, input.MaxTasks, input.TaskTurns = 8, 8, 16
			input.Evidence = &evidence.Scope{Paths: []string{"."}}
			if planned {
				input.Evidence.GraphPlan = &evidence.GraphPlan{RequiredInputs: []string{"pkg"}, ArtifactPaths: []string{"pkg/.build"}}
				if err := os.Mkdir(filepath.Join(input.Workspace, "pkg"), 0700); err != nil {
					t.Fatal(err)
				}
				for name, data := range map[string][]byte{"a": []byte(strings.Repeat("a", 12<<10)), "pkg/dependency": []byte("required"), "unrelated": make([]byte, 16<<20)} {
					if err := os.WriteFile(filepath.Join(input.Workspace, name), data, 0600); err != nil {
						t.Fatal(err)
					}
				}
				if tc.prompt == "scoped-check-document" {
					input.Evidence.GraphPlan = &evidence.GraphPlan{RequiredInputs: []string{}}
					if err := os.Mkdir(filepath.Join(input.Workspace, "pkg/.build"), 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(input.Workspace, "pkg/.build/cache"), make([]byte, 16<<20), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			spec := goalSpec(t, engine, input)
			spec.Grants.Write, spec.Grants.Exec = true, true
			spec.Limits.Runs, spec.Limits.ModelCalls = 16, 64
			spec.Commands = []core.GoalCommandGrant{{Argv: []string{"/usr/bin/printf", "checked"}},
				{Argv: []string{"/bin/sh", "-c", "echo changed > tree.txt"}}}
			admitted, err := engine.CreateGoal(t.Context(), spec)
			if err != nil {
				t.Fatal(err)
			}
			if err := engine.StartGoals(filepath.Join(config.Directory, "core.sock")); err != nil {
				t.Fatal(err)
			}
			changeGoal(t, engine, *admitted.Goal, "resume")
			held := waitGoal(t, engine, admitted.GoalID, func(g core.Goal) bool { return g.State != core.GoalActive })
			if held.State != core.GoalHeld || held.Reason != "check "+tc.outcome {
				t.Fatalf("the check ended as %+v", held)
			}
			var checkpoint struct {
				Build core.RunID `json:"build"`
			}
			if err := json.Unmarshal(held.Checkpoint, &checkpoint); err != nil || checkpoint.Build == "" {
				t.Fatalf("the fixture kept no Work node: %s %v", held.Checkpoint, err)
			}
			var check core.Run
			for _, run := range engine.List() {
				if run.Request.Goal != nil && run.Request.Goal.Purpose == "goal_check" {
					check = run
				}
			}
			var trees []*core.CheckTree
			var refs []core.CheckRef
			for _, event := range runEvents(t, engine, check.ID) {
				switch event.Kind {
				case "check_tree":
					trees = append(trees, event.CheckTree)
				case "command_finished":
					refs = append(refs, core.CheckRef{RunID: check.ID, Sequence: event.Sequence})
				}
			}
			switch {
			case tc.tree == "" && len(trees) != 0:
				t.Fatalf("a relay without write scopes recorded a check tree: %+v", trees[0])
			case tc.tree != "" && (len(trees) != 1 || trees[0].Verdict != tc.tree || !trees[0].Before.Complete):
				t.Fatalf("the check tree is %+v, want %s", trees, tc.tree)
			}
			review, err := engine.Review(t.Context(), checkpoint.Build, core.ReviewRequest{RequestID: "merged-review", Checks: refs})
			if err != nil || len(review.Review.Checks) != len(refs) || len(refs) == 0 || review.Review.Checks[0].Binding != tc.binding {
				t.Fatalf("the check was bound as %+v, want %s: %v", review.Review, tc.binding, err)
			}
			if planned {
				wantChecks := 1
				if tc.prompt == "scoped-check-artifact" {
					wantChecks = 2
				}
				if len(refs) != wantChecks || review.Review.Checks[len(refs)-1].Binding != tc.binding || !slices.Equal(changedPaths(review.Review), []string{"a"}) {
					t.Fatal(review.Review.Diff, review.Review.Checks)
				}
				page, err := engine.Manifest(t.Context(), checkpoint.Build, review.Sequence, review.Review.Target.Manifest.SHA256, 0, 256)
				if err != nil || !slices.ContainsFunc(page.Entries, func(e evidence.Entry) bool { return e.Path == "pkg/dependency" }) {
					t.Fatal(page, err)
				}
				if _, err := engine.Accept(t.Context(), checkpoint.Build, core.AcceptanceRequest{RequestID: "current", ReviewSequence: review.Sequence}); err != nil {
					t.Fatal(err)
				}
				if tc.prompt == "scoped-check-document" {
					info, err := os.Stat(filepath.Join(input.Workspace, "pkg/.build/cache"))
					if err != nil || info.Size() != 16<<20 {
						t.Fatalf("unrelated undeclared cache was changed: %v", err)
					}
				}
				if err := os.WriteFile(filepath.Join(input.Workspace, "pkg/dependency"), []byte("changed"), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := engine.Accept(t.Context(), checkpoint.Build, core.AcceptanceRequest{RequestID: "stale", ReviewSequence: review.Sequence}); !errors.Is(err, core.ErrConflict) {
					t.Fatal(err)
				}
			} else if len(refs) != 1 {
				t.Fatalf("expected one check: %v", refs)
			}
		})
	}
}
