package client

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestEffectiveReviewScopeIsBoundToTheTemplateAndSubmittedGraph(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*protocol.EvidenceScope)
		ok     bool
	}{
		{"complete dependency union", func(*protocol.EvidenceScope) {}, true},
		{"missing discovered input", func(s *protocol.EvidenceScope) { s.Paths = []string{"docs/ideas.md", "settings.json"} }, false},
		{"missing required input", func(s *protocol.EvidenceScope) { s.Paths = []string{"docs/ideas.md", "schema.json"} }, false},
		{"missing write target", func(s *protocol.EvidenceScope) { s.Paths = []string{"schema.json", "settings.json"} }, false},
		{"changed template", func(s *protocol.EvidenceScope) { s.TemplateSHA256 = strings.Repeat("f", 64) }, false},
		{"missing template", func(s *protocol.EvidenceScope) { s.TemplateSHA256 = "" }, false},
		{"changed artifacts", func(s *protocol.EvidenceScope) { s.GraphPlan.ArtifactPaths = []string{"schema.json"} }, false},
		{"changed required inputs", func(s *protocol.EvidenceScope) { s.GraphPlan.RequiredInputs = []string{} }, false},
		{"changed anchor coverage", func(s *protocol.EvidenceScope) { s.GraphPlan.AnchorCeiling = true }, false},
		{"ceiling captured before effects", func(s *protocol.EvidenceScope) {
			s.Paths = []string{".", "docs/ideas.md", "schema.json", "settings.json"}
		}, true},
		{"ceiling missing", func(*protocol.EvidenceScope) {}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGoalFixture(t, true)
			template := protocol.EvidenceScope{Paths: []string{"."},
				GraphPlan: &protocol.GraphEvidencePlan{RequiredInputs: []string{"settings.json"}, ArtifactPaths: []string{".dev"}}}
			f.goal.Spec.Template.Evidence = &template
			template.GraphPlan.AnchorCeiling = strings.HasPrefix(tc.name, "ceiling ")
			actual := normalizedEvidenceScope(template)
			actual.TemplateSHA256 = evidenceScopeDigest(template)
			actual.Paths = []string{"docs/ideas.md", "schema.json", "settings.json"}
			tc.change(&actual)
			request := protocol.GraphRequest{RequestID: "scope", EvidenceInputs: []string{"schema.json"},
				Nodes: []protocol.GraphNode{{Task: protocol.GraphTask{RequestID: "write", Prompt: "Record the idea",
					Mode: "work", AllowWrite: true, WriteScope: []string{"docs/ideas.md"}, MaxTurns: 4, Timeout: 600}}}}
			graph := map[string]any{"id": "G1", "parent_run_id": "lead", "root_run_id": "lead", "request": request,
				"state": "completed", "nodes": []map[string]any{{"id": "write", "task_request_id": "graph:G1:write", "run_id": "build", "state": "completed", "sequence": 2}}}
			f.graphs = map[string][]map[string]any{"lead": {graph}}
			input := f.goal.Spec.Template
			input.Evidence = &actual
			data, err := json.Marshal(map[string]any{
				"sequence": 1, "run_id": "build", "kind": "state", "time": "2026-11-22T10:30:00Z",
				"run": map[string]any{"request": input, "parent_run_id": "lead", "team_id": "G1",
					"task_request": protocol.GraphTask{RequestID: "graph:G1:write"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			var event protocol.Event
			if err := json.Unmarshal(data, &event); err != nil {
				t.Fatal(err)
			}
			target := reviewObservation{Scope: actual, PlanSHA256: evidenceScopeDigest(actual)}
			err = f.client.goalReviewScope(t.Context(), f.goal, []protocol.Event{event}, target)
			if (err == nil) != tc.ok {
				t.Fatalf("effective scope accepted=%t, want=%t: %v", err == nil, tc.ok, err)
			}
		})
	}
}

func TestNonGraphBuildRetainsExplicitInputsAlongsideTheWholeCeiling(t *testing.T) {
	for _, complete := range []bool{true, false} {
		f := newGoalFixture(t, true)
		template := protocol.EvidenceScope{Paths: []string{"."},
			GraphPlan: &protocol.GraphEvidencePlan{RequiredInputs: []string{"docs/a.md"}}}
		f.goal.Spec.Template.Evidence = &template
		actual := normalizedEvidenceScope(template)
		actual.TemplateSHA256 = evidenceScopeDigest(template)
		if complete {
			actual.Paths = []string{".", "docs/a.md"}
		}
		request := f.goal.Spec.Template
		request.Evidence = &actual
		data, err := json.Marshal(map[string]any{"sequence": 1, "run_id": "build", "kind": "state",
			"time": "2026-11-22T10:30:00Z", "run": map[string]any{"request": request, "parent_run_id": "lead",
				"task_request": protocol.GraphTask{RequestID: "single"}}})
		if err != nil {
			t.Fatal(err)
		}
		var event protocol.Event
		if err := json.Unmarshal(data, &event); err != nil {
			t.Fatal(err)
		}
		err = f.client.goalReviewScope(t.Context(), f.goal, []protocol.Event{event},
			reviewObservation{Scope: actual, PlanSHA256: evidenceScopeDigest(actual)})
		if (err == nil) != complete {
			t.Fatalf("explicit input retained=%t: %v", complete, err)
		}
	}
}

func TestLaterBuildVerifiesTheFailedFirstBuildsOriginalBaseline(t *testing.T) {
	for _, scenario := range []string{"copied failed baseline", "missing origin", "different goal", "changed observation", "chained origin", "outside anchor"} {
		t.Run(scenario, func(t *testing.T) {
			f := newGoalFixture(t, true)
			template := protocol.EvidenceScope{Paths: []string{"."}, GraphPlan: &protocol.GraphEvidencePlan{RequiredInputs: []string{}}}
			f.goal.Spec.Template.Evidence = &template
			actual := normalizedEvidenceScope(template)
			actual.Paths, actual.TemplateSHA256 = []string{"a.md", "b.md"}, evidenceScopeDigest(template)
			request := f.goal.Spec.Template
			request.Mode, request.AllowWrite, request.AllowExec = "work", true, false
			request.Evidence, request.Intent = &actual, &protocol.IntentReference{}
			*request.Intent = f.goal.Intent.Reference()
			request.Goal = &protocol.GoalReference{ID: f.goal.ID, OperationID: "work"}
			if scenario == "different goal" {
				request.Goal.ID = "other"
			}
			workspace := map[string]any{"scope": actual, "workspace": "/work", "complete": true,
				"sha256": strings.Repeat("d", 64), "plan_sha256": evidenceScopeDigest(actual),
				"manifest": map[string]any{"sha256": strings.Repeat("e", 64), "count": 2}}
			admission := func(id, parent, team, task string, req protocol.Request) map[string]any {
				return map[string]any{"sequence": uint64(1), "run_id": id, "kind": "state", "time": "2026-11-22T10:30:00Z", "intent": f.goal.Intent,
					"run": map[string]any{"id": id, "request": req, "parent_run_id": parent, "team_id": team,
						"task_request": protocol.GraphTask{RequestID: task}}}
			}
			anchor := admission("anchor", "early", "G1", "graph:G1:first", request)
			baseline := map[string]any{"sequence": uint64(2), "run_id": "anchor", "kind": "workspace_baseline", "time": "2026-11-22T10:30:01Z", "workspace": workspace}
			if scenario == "chained origin" {
				baseline["workspace_origin"] = protocol.IntentEvidenceRef{RunID: "older", Sequence: 2}
			}
			f.runs["anchor"] = assessmentRun("anchor", protocol.Failed, 3, request)
			f.events["anchor"] = []map[string]any{anchor, baseline}
			graph := func(id, parent, task, run string, paths []string) map[string]any {
				return map[string]any{"id": id, "parent_run_id": parent, "root_run_id": parent, "state": "completed",
					"request": protocol.GraphRequest{RequestID: id, Nodes: []protocol.GraphNode{{Task: protocol.GraphTask{
						RequestID: task, Prompt: "Write the assigned files", Mode: "work", AllowWrite: true, WriteScope: paths, MaxTurns: 4, Timeout: 600}}}},
					"nodes": []map[string]any{{"id": task, "task_request_id": "graph:" + id + ":" + task, "run_id": run, "state": "completed", "sequence": 3}}}
			}
			currentPaths := []string{"b.md"}
			if scenario == "outside anchor" {
				currentPaths = []string{"c.md"}
			}
			first := graph("G1", "early", "first", "anchor", []string{"a.md", "b.md"})
			first["state"] = "failed"
			first["nodes"].([]map[string]any)[0]["state"] = "failed"
			f.graphs = map[string][]map[string]any{"early": {first},
				"later": {graph("G2", "later", "second", "build", currentPaths)}}
			current := admission("build", "later", "G2", "graph:G2:second", request)
			copied := map[string]any{"sequence": 2, "run_id": "build", "kind": "workspace_baseline", "time": "2026-11-22T10:31:00Z",
				"workspace": workspace, "workspace_origin": protocol.IntentEvidenceRef{RunID: "anchor", Sequence: 2}}
			if scenario == "missing origin" {
				delete(copied, "workspace_origin")
			}
			if scenario == "changed observation" {
				changed := map[string]any{}
				for k, v := range workspace {
					changed[k] = v
				}
				changed["sha256"] = strings.Repeat("f", 64)
				copied["workspace"] = changed
			}
			var events []protocol.Event
			for _, row := range []map[string]any{current, copied} {
				var event protocol.Event
				if err := json.Unmarshal(goalRaw(row), &event); err != nil {
					t.Fatal(err)
				}
				events = append(events, event)
			}
			err := f.client.goalReviewScope(t.Context(), f.goal, events,
				reviewObservation{Scope: actual, PlanSHA256: evidenceScopeDigest(actual)})
			if (err == nil) != (scenario == "copied failed baseline") {
				t.Fatalf("%s: %v", scenario, err)
			}
		})
	}
}
