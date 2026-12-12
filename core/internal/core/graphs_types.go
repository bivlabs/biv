package core

import "time"

type GraphRequest struct {
	RequestID      string      `json:"request_id"`
	Nodes          []GraphNode `json:"nodes"`
	EvidenceInputs []string    `json:"evidence_inputs,omitempty"`
}

type GraphNode struct {
	Task  TaskRequest `json:"task"`
	After []string    `json:"after,omitempty"`
}

type GraphState string

const (
	GraphWaiting     GraphState = "waiting"
	GraphRunning     GraphState = "running"
	GraphCompleted   GraphState = "completed"
	GraphFailed      GraphState = "failed"
	GraphCancelled   GraphState = "cancelled"
	GraphInterrupted GraphState = "interrupted"
	GraphBlocked     GraphState = "blocked"
)

type GraphNodeView struct {
	ID            string           `json:"id"`
	After         []string         `json:"after,omitempty"`
	TaskRequestID string           `json:"task_request_id"`
	RunID         RunID            `json:"run_id"`
	State         GraphState       `json:"state"`
	Reason        string           `json:"reason,omitempty"`
	Sequence      uint64           `json:"sequence,omitempty"`
	PlanWait      *PlanLimitWait   `json:"plan_wait,omitempty"`
	SlotWait      *SlotUnavailable `json:"slot_wait,omitempty"`
}

type GraphView struct {
	ID              string          `json:"id"`
	ParentRunID     RunID           `json:"parent_run_id"`
	RootRunID       RunID           `json:"root_run_id"`
	Request         GraphRequest    `json:"request"`
	Nodes           []GraphNodeView `json:"nodes"`
	State           GraphState      `json:"state"`
	CancelRequested bool            `json:"cancel_requested,omitempty"`
}

type GraphProgress struct {
	GraphID  string           `json:"graph_id"`
	NodeID   string           `json:"node_id,omitempty"`
	RunID    RunID            `json:"run_id,omitempty"`
	State    GraphState       `json:"state"`
	Reason   string           `json:"reason,omitempty"`
	Sequence uint64           `json:"sequence,omitempty"`
	PlanWait *PlanLimitWait   `json:"plan_wait,omitempty"`
	SlotWait *SlotUnavailable `json:"slot_wait,omitempty"`
}

type graphRun struct {
	receipt Event
	nodes   []GraphNodeView
	cancel  bool
	held    map[string]time.Duration
	timer   *time.Timer
}

func cloneGraphRequest(input GraphRequest) GraphRequest {
	input.EvidenceInputs = append([]string(nil), input.EvidenceInputs...)
	input.Nodes = append([]GraphNode(nil), input.Nodes...)
	for i := range input.Nodes {
		input.Nodes[i].After = append([]string(nil), input.Nodes[i].After...)
	}
	return input
}
