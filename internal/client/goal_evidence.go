package client

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/bivlabs/biv/internal/protocol"
)

func normalizedEvidenceScope(scope protocol.EvidenceScope) protocol.EvidenceScope {
	normalize := func(values []string) []string {
		if len(values) == 0 {
			return nil
		}
		values = slices.Clone(values)
		slices.Sort(values)
		return slices.Compact(values)
	}
	scope.Paths, scope.Exclude = normalize(scope.Paths), normalize(scope.Exclude)
	if scope.GraphPlan != nil {
		scope.GraphPlan = &protocol.GraphEvidencePlan{
			RequiredInputs: normalize(scope.GraphPlan.RequiredInputs),
			ArtifactPaths:  normalize(scope.GraphPlan.ArtifactPaths),
			AnchorCeiling:  scope.GraphPlan.AnchorCeiling,
		}
		if scope.GraphPlan.RequiredInputs == nil {
			scope.GraphPlan.RequiredInputs = []string{}
		}
	}
	return scope
}

func evidenceScopeDigest(scope protocol.EvidenceScope) string {
	data, err := json.Marshal(normalizedEvidenceScope(scope))
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func sameGoalScope(a, b protocol.EvidenceScope) bool {
	return reflect.DeepEqual(normalizedEvidenceScope(a), normalizedEvidenceScope(b))
}

func (c *Client) goalReviewScope(ctx context.Context, g protocol.Goal, events []protocol.Event, target reviewObservation) error {
	template := g.Spec.Template.Evidence
	if template == nil || len(events) == 0 {
		return fmt.Errorf("review has no admitted evidence scope")
	}
	if template.GraphPlan == nil {
		if !sameGoalScope(*template, target.Scope) {
			return fmt.Errorf("review changed the pinned evidence scope")
		}
		return nil
	}
	var admission struct {
		Run struct {
			Request protocol.Request `json:"request"`
		} `json:"run"`
	}
	if err := json.Unmarshal(goalRaw(events[0]), &admission); err != nil {
		return err
	}
	request := admission.Run.Request
	if request.Evidence == nil || !sameGoalScope(*request.Evidence, target.Scope) {
		return fmt.Errorf("review changed its Work's admitted evidence scope")
	}
	expected, err := c.submittedEvidenceScope(ctx, g, events[0])
	if err != nil {
		return err
	}
	for _, event := range events {
		if event.Kind != "workspace_baseline" {
			continue
		}
		var copied struct {
			Workspace json.RawMessage             `json:"workspace"`
			Origin    *protocol.IntentEvidenceRef `json:"workspace_origin"`
		}
		if err := json.Unmarshal(goalRaw(event), &copied); err != nil {
			return err
		}
		if copied.Origin == nil {
			break
		}
		if copied.Origin.RunID == event.RunID || protocol.ValidateID(copied.Origin.RunID) != nil || copied.Origin.Sequence == 0 {
			return fmt.Errorf("copied baseline has an invalid original reference")
		}
		anchor, err := c.intentSubjectPrefix(ctx, *copied.Origin)
		if err != nil {
			return err
		}
		var admitted struct {
			Run struct {
				Request protocol.Request `json:"request"`
			} `json:"run"`
			Intent *protocol.IntentRecord `json:"intent"`
		}
		if err := json.Unmarshal(goalRaw(anchor[0]), &admitted); err != nil {
			return err
		}
		a := admitted.Run.Request
		if a.Mode != "work" || a.Goal == nil || a.Goal.ID != g.ID || a.Workspace != g.Spec.Template.Workspace ||
			a.Intent == nil || *a.Intent != g.Intent.Reference() || admitted.Intent == nil || admitted.Intent.Reference() != g.Intent.Reference() ||
			a.Evidence == nil || !sameGoalScope(*a.Evidence, target.Scope) {
			return fmt.Errorf("original baseline belongs to a different work admission")
		}
		original := anchor[len(anchor)-1]
		var base struct {
			Workspace json.RawMessage             `json:"workspace"`
			Origin    *protocol.IntentEvidenceRef `json:"workspace_origin"`
		}
		if err := json.Unmarshal(goalRaw(original), &base); err != nil {
			return err
		}
		if original.Kind != "workspace_baseline" || base.Origin != nil {
			return fmt.Errorf("baseline origin does not name the original committed observation")
		}
		var identities [2]any
		for i, raw := range []json.RawMessage{copied.Workspace, base.Workspace} {
			decoder := json.NewDecoder(strings.NewReader(string(raw)))
			decoder.UseNumber()
			if err := decoder.Decode(&identities[i]); err != nil {
				return err
			}
		}
		if !reflect.DeepEqual(identities[0], identities[1]) {
			return fmt.Errorf("copied baseline changed its pre-effect observation")
		}
		for _, path := range expected.Paths {
			if !slices.ContainsFunc(target.Scope.Paths, func(parent string) bool {
				name, root := strings.ToLower(path), strings.ToLower(parent)
				return root == "." || name == root || strings.HasPrefix(name, root+"/")
			}) {
				return fmt.Errorf("current verification inputs are outside the original baseline")
			}
		}
		expected, err = c.submittedEvidenceScope(ctx, g, anchor[0])
		if err != nil {
			return err
		}
		break
	}
	if !sameGoalScope(expected, target.Scope) || target.PlanSHA256 != evidenceScopeDigest(target.Scope) {
		return fmt.Errorf("review differs from the pinned template and submitted verification inputs")
	}
	return nil
}

func (c *Client) submittedEvidenceScope(ctx context.Context, g protocol.Goal, event protocol.Event) (protocol.EvidenceScope, error) {
	var admission struct {
		Run struct {
			ParentRunID string              `json:"parent_run_id"`
			TeamID      string              `json:"team_id"`
			TaskRequest *protocol.GraphTask `json:"task_request"`
		} `json:"run"`
	}
	if err := json.Unmarshal(goalRaw(event), &admission); err != nil {
		return protocol.EvidenceScope{}, err
	}
	template := g.Spec.Template.Evidence
	expected := normalizedEvidenceScope(*template)
	expected.TemplateSHA256 = ""
	expected.TemplateSHA256 = evidenceScopeDigest(expected)
	expected.Paths = slices.Concat(expected.GraphPlan.RequiredInputs, template.Paths)
	if task := admission.Run.TaskRequest; task != nil && strings.HasPrefix(task.RequestID, "graph:") {
		graphs, err := c.Graphs(ctx, admission.Run.ParentRunID)
		if err != nil {
			return protocol.EvidenceScope{}, err
		}
		found := false
		for _, graph := range graphs {
			if graph.ID != admission.Run.TeamID || !slices.ContainsFunc(graph.Nodes, func(node protocol.GraphNodeView) bool {
				return node.RunID == event.RunID
			}) {
				continue
			}
			if found {
				return protocol.EvidenceScope{}, fmt.Errorf("Work belongs to more than one evidence plan")
			}
			found = true
			paths := slices.Concat(expected.GraphPlan.RequiredInputs, graph.Request.EvidenceInputs)
			whole := expected.GraphPlan.AnchorCeiling
			for _, node := range graph.Request.Nodes {
				t := node.Task
				paths = append(paths, t.WriteScope...)
				whole = whole || t.AllowExec || t.AllowDelegate || t.AllowWrite && len(t.WriteScope) == 0
			}
			if whole || len(paths) == 0 {
				paths = append(paths, template.Paths...)
			}
			expected.Paths = paths
		}
		if !found {
			return protocol.EvidenceScope{}, fmt.Errorf("review lacks the original submitted evidence plan")
		}
	}
	return expected, nil
}
