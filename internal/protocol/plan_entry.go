package protocol

import (
	"encoding/json"
	"fmt"
)

type PlanEntry struct {
	Observation  WorkspaceInspection `json:"observation"`
	SessionIndex int                 `json:"session_index"`
	Delegated    bool                `json:"delegated"`
	Caller       *IntentCaller       `json:"caller,omitempty"`
	Interview    string              `json:"interview"`
}

func DecodePlanEntry(event Event) (PlanEntry, error) {
	var body struct {
		Run struct {
			SessionIndex int    `json:"session_index"`
			ParentRunID  string `json:"parent_run_id"`
			Request      struct {
				Workspace        string           `json:"workspace"`
				Mode             string           `json:"mode"`
				ObserveWorkspace bool             `json:"observe_workspace"`
				Intent           *IntentReference `json:"intent"`
			} `json:"request"`
		} `json:"run"`
		Workspace *WorkspaceInspection `json:"workspace_entry"`
		Intent    *IntentRecord        `json:"intent"`
	}
	if event.Kind != "state" || event.Sequence != 1 || json.Unmarshal(event.raw, &body) != nil ||
		body.Workspace == nil || body.Workspace.Workspace != body.Run.Request.Workspace || body.Run.SessionIndex < 1 ||
		body.Run.Request.Mode != "plan" || !body.Run.Request.ObserveWorkspace ||
		(body.Intent == nil) != (body.Run.Request.Intent == nil) {
		return PlanEntry{}, fmt.Errorf("%w: missing original Plan entry observation", ErrProtocol)
	}
	entry := PlanEntry{Observation: *body.Workspace, SessionIndex: body.Run.SessionIndex,
		Delegated: body.Run.ParentRunID != "", Interview: "caller-unrecorded"}
	if body.Intent != nil {
		document, err := ParseIntentDocument(body.Intent.Change.Document)
		if err != nil || body.Intent.Change.Workspace != body.Workspace.Workspace ||
			body.Intent.Reference() != *body.Run.Request.Intent {
			return PlanEntry{}, fmt.Errorf("%w: entry intent differs from workspace", ErrProtocol)
		}
		entry.Caller = &document.Caller
		if document.Caller.Kind == "human" {
			entry.Interview = "purpose"
			if entry.Observation.Kind == "existing" {
				entry.Interview = "continuation-reason"
			}
		} else {
			entry.Interview = "agent-brief"
		}
	}
	if entry.Delegated {
		entry.Interview = "agent-brief"
	} else if entry.SessionIndex > 1 {
		entry.Interview = "session-continuation"
	}
	return entry, nil
}
