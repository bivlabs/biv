package client

import (
	"encoding/json"
	"fmt"

	"github.com/bivlabs/biv/internal/protocol"
)

type reviewObservation struct {
	Complete   bool                   `json:"complete"`
	SHA256     string                 `json:"sha256"`
	Workspace  string                 `json:"workspace"`
	Scope      protocol.EvidenceScope `json:"scope"`
	PlanSHA256 string                 `json:"plan_sha256,omitempty"`
}

func reviewBaseline(events []protocol.Event, sequence uint64, workspace string) (reviewObservation, error) {
	if sequence < 2 || sequence > uint64(len(events)) {
		return reviewObservation{}, fmt.Errorf("%w: review baseline event is missing", protocol.ErrProtocol)
	}
	var admission struct {
		Run struct {
			Request struct {
				Workspace string `json:"workspace"`
			} `json:"request"`
		} `json:"run"`
	}
	var baseline struct {
		Workspace *reviewObservation `json:"workspace"`
	}
	first, err := json.Marshal(events[0])
	if err != nil {
		return reviewObservation{}, err
	}
	event := events[sequence-1]
	raw, err := json.Marshal(event)
	if err != nil {
		return reviewObservation{}, err
	}
	if json.Unmarshal(first, &admission) != nil || admission.Run.Request.Workspace != workspace ||
		json.Unmarshal(raw, &baseline) != nil || event.Kind != "workspace_baseline" ||
		event.RunID != events[0].RunID || baseline.Workspace == nil || !baseline.Workspace.Complete ||
		baseline.Workspace.Workspace == "" || !protocol.GoalDigest(baseline.Workspace.SHA256) ||
		baseline.Workspace.Scope.Validate() != nil {
		return reviewObservation{}, fmt.Errorf("%w: review baseline differs from the admitted workspace", protocol.ErrProtocol)
	}
	if baseline.Workspace.Scope.GraphPlan != nil && baseline.Workspace.PlanSHA256 != evidenceScopeDigest(baseline.Workspace.Scope) {
		return reviewObservation{}, fmt.Errorf("%w: review baseline has an invalid evidence plan digest", protocol.ErrProtocol)
	}
	return *baseline.Workspace, nil
}
