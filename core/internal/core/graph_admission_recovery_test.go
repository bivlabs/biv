package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestGraphEvidencePreflightRetainsCauseAndCanRetryWithoutChildReservations(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	defer close(release)
	engine := goalGraphEngine(t, func(provider.Input) provider.Turn {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return provider.Turn{Text: "Graph observed."}
	}, writeOnce)
	var source string
	startGoalLead(t, engine, func(spec *core.GoalSpec) {
		spec.Template.MaxTasks, spec.Template.TaskTurns = 2, 4
		source = filepath.Join(spec.Template.Workspace, "source.txt")
		if err := os.WriteFile(source, []byte(strings.Repeat("x", evidence.MaxFileBytes+1)), 0600); err != nil {
			t.Fatal(err)
		}
	})
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("lead did not start")
	}
	lead := leadRun(t, engine)
	graph := core.GraphRequest{RequestID: "retryable", Nodes: []core.GraphNode{
		goalNode("early", "work", true), goalNode("late", "work", true, "early")}}
	if _, err := engine.SubmitGraph(ctx, lead.ID, graph); err == nil || !strings.Contains(err.Error(), "source.txt") {
		t.Fatalf("incomplete baseline lost its actual path: %v", err)
	}
	event := runEvent(t, engine, lead.ID, func(e core.Event) bool { return e.Kind == "graph_admission_failed" })
	data, err := json.Marshal(graph)
	if err != nil {
		t.Fatal(err)
	}
	report := event.GraphAdmission
	if report == nil || report.RequestID != graph.RequestID || report.GraphID == "" || report.Stage != "evidence" ||
		report.ExecutionStarted || report.RetryCondition == "" || !strings.Contains(report.Cause, "source.txt") ||
		report.RequestSHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatalf("admission diagnosis is not bound to its failed request: %+v", report)
	}
	for _, run := range engine.List() {
		if run.ParentRunID == lead.ID {
			t.Fatalf("failed preflight recorded a child: %+v", run)
		}
	}
	tasks, err := engine.Tasks(lead.ID)
	if err != nil || tasks.ReservedTasks != 0 || tasks.ReservedTurns != 0 {
		t.Fatalf("preflight consumed execution reservations: %+v %v", tasks, err)
	}
	changed := graph
	changed.Nodes = slices.Clone(graph.Nodes)
	changed.Nodes[0].Task.WriteScope = []string{"only-this.txt"}
	checkFailure := func(input core.GraphRequest, count int) string {
		t.Helper()
		if _, err := engine.SubmitGraph(ctx, lead.ID, input); !errors.Is(err, core.ErrConflict) {
			t.Fatalf("expected pre-execution evidence rejection: %v", err)
		}
		failures := admissions(t, engine, lead)
		a := failures[len(failures)-1]
		if a.Repeated != count || a.Blocked || a.Stage != "evidence" {
			t.Fatalf("wrong progress after changed scope or observation: %+v", a)
		}
		return a.Fingerprint
	}
	if fp := checkFailure(changed, 1); fp == report.Fingerprint || checkFailure(changed, 2) != fp {
		t.Fatal("a changed write scope and an unchanged retry were indistinguishable")
	}
	if err := os.Truncate(source, evidence.MaxFileBytes+2); err != nil {
		t.Fatal(err)
	}
	checkFailure(changed, 1)
	if err := os.WriteFile(source, []byte("the input is ready\n"), 0600); err != nil {
		t.Fatal(err)
	}
	receipt, err := engine.SubmitGraph(ctx, lead.ID, graph)
	if err != nil {
		t.Fatal(err)
	}
	if view := graphTerminal(t, engine, receipt); view.State != core.GraphCompleted {
		t.Fatalf("repaired input could not continue within the same task: %+v", view)
	}
	_, events, _, err := engine.Snapshot(lead.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	failures := 0
	for _, event := range events {
		if event.Kind == "graph_admission_failed" {
			failures++
		}
	}
	if failures != 4 {
		t.Fatalf("successful retry discarded or duplicated the prior diagnosis: %d", failures)
	}
	overlap := core.GraphRequest{RequestID: "overlap", Nodes: []core.GraphNode{
		goalNode("left", "work", true), goalNode("right", "work", true)}}
	for i := range overlap.Nodes {
		overlap.Nodes[i].Task.WriteScope = []string{"same.txt"}
	}
	if _, err := engine.SubmitGraph(ctx, lead.ID, overlap); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("overlapping writers were admitted: %v", err)
	}
	diagnosis := runEvent(t, engine, lead.ID, func(e core.Event) bool {
		return e.Kind == "graph_admission_failed" && e.GraphAdmission != nil && e.GraphAdmission.RequestID == "overlap"
	})
	if diagnosis.GraphAdmission.Stage != "request" || diagnosis.GraphAdmission.ExecutionStarted ||
		!strings.Contains(diagnosis.GraphAdmission.Cause, "overlap") {
		t.Fatalf("early graph validation lost its cause: %+v", diagnosis.GraphAdmission)
	}
}

func TestLaterGraphsCannotLoseDependenciesBehindTheFirstBuild(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	defer close(release)
	engine := goalGraphEngine(t, func(provider.Input) provider.Turn {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return provider.Turn{Text: "Graph observed."}
	}, writeOnce)
	startGoalLead(t, engine, func(spec *core.GoalSpec) {
		spec.Template.Evidence.GraphPlan = &evidence.GraphPlan{RequiredInputs: []string{"source.txt"}}
		if err := os.WriteFile(filepath.Join(spec.Template.Workspace, "source.txt"), []byte("required input"), 0600); err != nil {
			t.Fatal(err)
		}
	})
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("lead did not start")
	}
	lead := leadRun(t, engine)
	first := core.GraphRequest{RequestID: "first", Nodes: []core.GraphNode{goalNode("a", "work", true)}}
	first.Nodes[0].Task.WriteScope = []string{"a.txt"}
	admitted, err := engine.SubmitGraph(ctx, lead.ID, first)
	if err != nil {
		t.Fatal(err)
	}
	if graphTerminal(t, engine, admitted).State != core.GraphCompleted {
		t.Fatal("first graph failed")
	}
	second := core.GraphRequest{RequestID: "second", EvidenceInputs: []string{"later-dependency.txt"},
		Nodes: []core.GraphNode{goalNode("b", "work", true)}}
	second.Nodes[0].Task.WriteScope = []string{"b.txt"}
	if _, err := engine.SubmitGraph(ctx, lead.ID, second); !errors.Is(err, core.ErrConflict) || !strings.Contains(err.Error(), "first Work baseline") {
		t.Fatalf("later scope silently disappeared behind the first Work: %v", err)
	}
	for _, run := range engine.List() {
		if run.TaskRequest != nil && run.TaskRequest.Prompt == "b" {
			t.Fatal("wider graph started effects before a new baseline")
		}
	}
}

func TestFirstBuildBaselineSurvivesFailureAndNarrowerGraphs(t *testing.T) {
	for _, test := range []struct {
		name     string
		fails    bool
		unscoped bool
		ceiling  bool
	}{{"completed", false, false, false}, {"failed", true, false, false}, {"non-graph", false, true, false}, {"exec-repair", true, false, true}} {
		t.Run(test.name, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			defer close(release)
			engine := goalGraphEngine(t, func(provider.Input) provider.Turn {
				close(started)
				select {
				case <-release:
				case <-ctx.Done():
				}
				return provider.Turn{Text: "Graph observed."}
			}, func(ctx context.Context, name string, in provider.Input) (provider.Turn, error) {
				if name == "first" {
					if len(in.Messages) == 1 {
						return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "first-write", Name: "write_file",
							Arguments: json.RawMessage(`{"path":"a.txt","content":"first effect"}`)}}}, nil
					}
					return provider.Turn{Text: "first finished"}, nil
				}
				if test.ceiling && name == "b" && len(in.Messages) == 1 {
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "repair", Name: "run_command",
						Arguments: json.RawMessage(`{"argv":["/bin/sh","-c","printf repaired > b.txt"],"timeout_seconds":5}`)}}}, nil
				}
				return writeOnce(ctx, name, in)
			})
			goal := startGoalLead(t, engine, func(spec *core.GoalSpec) {
				spec.Template.Evidence.GraphPlan = &evidence.GraphPlan{RequiredInputs: []string{}}
				if test.ceiling {
					spec.Template.Mode, spec.Template.AllowExec, spec.Grants.Exec = "work", true, true
					spec.Template.Evidence.GraphPlan.AnchorCeiling = true
					spec.Policy.Args = []string{"-test.run=^TestCeilingLeadPolicyProcess$", "--", "ceiling-lead-fixture"}
					if err := os.WriteFile(filepath.Join(spec.Template.Workspace, "dependency"), []byte("original"), 0600); err != nil {
						t.Fatal(err)
					}
					for _, dir := range []string{"noise", "src"} {
						if err := os.Mkdir(filepath.Join(spec.Template.Workspace, dir), 0700); err != nil {
							t.Fatal(err)
						}
					}
					for i := range evidence.MaxEntries + 1 {
						if err := os.WriteFile(filepath.Join(spec.Template.Workspace, "noise", fmt.Sprint(i)), nil, 0600); err != nil {
							t.Fatal(err)
						}
					}
					if err := os.WriteFile(filepath.Join(spec.Template.Workspace, "src", "input"), []byte("needed"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			})
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("lead did not start")
			}
			lead := leadRun(t, engine)
			first := core.GraphRequest{RequestID: "first", Nodes: []core.GraphNode{goalNode("first", "work", true)}}
			first.Nodes[0].Task.WriteScope = []string{"a.txt", "b.txt"}
			if test.ceiling {
				first.Nodes[0].Task.WriteScope = []string{"a.txt"}
				first.EvidenceInputs = []string{"src"}
			}
			if test.fails {
				first.Nodes[0].Task.MaxTurns = 1
			}
			var firstRun core.RunID
			if test.unscoped {
				task := first.Nodes[0].Task
				task.WriteScope = nil
				run, err := engine.Delegate(ctx, lead.ID, task)
				if err != nil || run.Request.Evidence == nil || run.Request.Evidence.TemplateSHA256 == "" {
					t.Fatalf("non-graph Work has no effective binding: %+v %v", run, err)
				}
				if completed(t, engine, run.ID).State != core.Completed {
					t.Fatal("non-graph Work failed")
				}
				firstRun = run.ID
			} else {
				receipt, err := engine.SubmitGraph(ctx, lead.ID, first)
				if err != nil {
					t.Fatal(err)
				}
				state := graphTerminal(t, engine, receipt)
				want := core.GraphCompleted
				if test.fails {
					want = core.GraphFailed
				}
				if state.State != want {
					t.Fatalf("first writer state: %s", state.State)
				}
				firstRun = receipt.Graph.Nodes[0].RunID
			}
			anchor := baselines(t, engine, firstRun)[0]
			if test.ceiling {
				child, _, err := engine.Status(firstRun)
				if err != nil || child.Request.AllowExec || !slices.Equal(child.TaskRequest.WriteScope, []string{"a.txt"}) ||
					!slices.Equal(anchor.Scope.Paths, []string{".", "a.txt", "src"}) {
					t.Fatalf("first writer authority or pre-effect scope: %+v %+v %v", child.TaskRequest, anchor.Scope, err)
				}
				if !slices.ContainsFunc(anchor.Entries, func(e evidence.Entry) bool { return e.Path == "src/input" && string(e.Content) == "needed" }) {
					t.Fatal("first baseline omitted declared graph input behind unrelated entries")
				}
			}
			original := runEvent(t, engine, firstRun, func(event core.Event) bool { return event.Kind == "workspace_baseline" })
			var last core.RunID
			for _, name := range []string{"a", "b"} {
				next := core.GraphRequest{RequestID: name, Nodes: []core.GraphNode{goalNode(name, "work", true)}}
				next.Nodes[0].Task.WriteScope = []string{name + ".txt"}
				next.Nodes[0].Task.AllowExec = test.ceiling && name == "b"
				receipt, err := engine.SubmitGraph(ctx, lead.ID, next)
				if err != nil {
					t.Fatalf("covered subset %s refused: %v", name, err)
				}
				if graphTerminal(t, engine, receipt).State != core.GraphCompleted {
					t.Fatal("subset graph failed")
				}
				last = receipt.Graph.Nodes[0].RunID
				base := baselines(t, engine, last)[0]
				if base.SHA256 != anchor.SHA256 || base.PlanSHA256 != anchor.PlanSHA256 {
					t.Fatal("later graph replaced the original pre-effect baseline")
				}
				copy := runEvent(t, engine, last, func(event core.Event) bool { return event.Kind == "workspace_baseline" })
				if copy.WorkspaceOrigin == nil || copy.WorkspaceOrigin.RunID != firstRun ||
					copy.WorkspaceOrigin.Sequence != original.Sequence {
					t.Fatalf("copied baseline lost its immutable origin: %+v", copy.WorkspaceOrigin)
				}
			}
			review, err := engine.Review(ctx, last, core.ReviewRequest{RequestID: "all-effects"})
			if err != nil || strings.Join(changedPaths(review.Review), ",") != "a.txt,b.txt" {
				t.Fatalf("failed or earlier effects vanished from review: %+v %v", review.Review, err)
			}
			if test.ceiling {
				ws := goal.Spec.Template.Workspace
				if data, err := os.ReadFile(filepath.Join(ws, "b.txt")); err != nil || string(data) != "repaired" {
					t.Fatalf("exec repair did not run: %q %v", data, err)
				}
				if _, err := engine.Accept(ctx, last, core.AcceptanceRequest{RequestID: "current", ReviewSequence: review.Sequence}); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(ws, "dependency"), []byte("changed"), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := engine.Accept(ctx, last, core.AcceptanceRequest{RequestID: "stale", ReviewSequence: review.Sequence}); !errors.Is(err, core.ErrConflict) {
					t.Fatalf("accepted stale review after ceiling-only dependency changed: %v", err)
				}
			}
		})
	}
}

func TestExternalSubmissionsCannotForgeEffectiveEvidenceBinding(t *testing.T) {
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{Text: "read"}, nil
	}})
	input := request(t)
	input.Evidence = &evidence.Scope{Paths: []string{"."}, GraphPlan: &evidence.GraphPlan{RequiredInputs: []string{}},
		TemplateSHA256: strings.Repeat("a", 64)}
	if _, err := engine.Submit(t.Context(), input); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("caller forged an effective scope: %v", err)
	}
	spec := goalSpec(t, engine, input)
	if _, err := engine.CreateGoal(t.Context(), spec); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("goal accepted a forged template binding: %v", err)
	}
	input.Evidence.TemplateSHA256 = ""
	run, err := engine.Submit(t.Context(), input)
	if err != nil || run.Request.Evidence.TemplateSHA256 == "" || completed(t, engine, run.ID).State != core.Completed {
		t.Fatalf("ordinary submission did not bind its own full scope: %+v %v", run, err)
	}
}
