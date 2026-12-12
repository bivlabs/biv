package protocol

import (
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

type GraphTask struct {
	RequestID        string   `json:"request_id"`
	Prompt           string   `json:"prompt"`
	Role             string   `json:"role,omitempty"`
	Context          string   `json:"context,omitempty"`
	Instructions     string   `json:"instructions,omitempty"`
	ModelSlot        string   `json:"model_slot,omitempty"`
	Batch            int      `json:"batch,omitempty"`
	WriteScope       []string `json:"write_scope,omitempty"`
	Mode             string   `json:"mode"`
	Investigation    bool     `json:"investigation,omitempty"`
	AllowWrite       bool     `json:"allow_write"`
	AllowExec        bool     `json:"allow_exec"`
	AllowDelegate    bool     `json:"allow_delegate"`
	AllowMemoryWrite bool     `json:"allow_memory_write,omitempty"`
	MaxTurns         int      `json:"max_turns"`
	MaxTokens        int      `json:"max_tokens"`
	Timeout          int      `json:"timeout_seconds"`
}

type GraphNode struct {
	Task  GraphTask `json:"task"`
	After []string  `json:"after,omitempty"`
}

type GraphRequest struct {
	RequestID      string      `json:"request_id"`
	Nodes          []GraphNode `json:"nodes"`
	EvidenceInputs []string    `json:"evidence_inputs,omitempty"`
}

func (r GraphRequest) Validate() error {
	if len(r.EvidenceInputs) > 0 {
		if err := (EvidenceScope{Paths: r.EvidenceInputs}).Validate(); err != nil {
			return err
		}
	}
	if ValidateID(r.RequestID) != nil || len(r.Nodes) < 1 || len(r.Nodes) > 16 {
		return fmt.Errorf("%w: graph requires an ID and 1..16 nodes", ErrInvalid)
	}
	nodes := make(map[string]GraphNode)
	bytes := 0
	for _, node := range r.Nodes {
		task := node.Task
		if ValidateID(task.RequestID) != nil || strings.TrimSpace(task.Prompt) == "" ||
			task.MaxTurns < 1 || task.MaxTurns > 100 || task.MaxTokens < 0 || task.MaxTokens > MaxOutputTokens ||
			task.Timeout < 1 || task.Timeout > 86400 || task.Batch < 0 ||
			task.ModelSlot != "" && !modelSlotName.MatchString(task.ModelSlot) {
			return fmt.Errorf("%w: invalid graph task identity, prompt, slot or limits", ErrInvalid)
		}
		switch task.Mode {
		case "", "plan":
			if task.AllowWrite || task.AllowMemoryWrite || task.AllowExec && !task.Investigation {
				return fmt.Errorf("%w: read-only graph task cannot carry mutation grants", ErrInvalid)
			}
		case "work":
		default:
			return fmt.Errorf("%w: graph task mode must be plan or work", ErrInvalid)
		}
		if task.Investigation && (task.Mode != "" && task.Mode != "plan" || !task.AllowExec) {
			return fmt.Errorf("%w: investigation requires Plan with command authority", ErrInvalid)
		}
		if err := validWriteScope(task); err != nil {
			return err
		}
		if _, exists := nodes[task.RequestID]; exists {
			return fmt.Errorf("%w: duplicate graph node ID", ErrInvalid)
		}
		nodes[task.RequestID] = node
		bytes += len(task.Prompt)
	}
	if bytes > 1<<20 {
		return fmt.Errorf("%w: graph prompt total exceeds 1 MiB", ErrInvalid)
	}
	for id, node := range nodes {
		seen := make(map[string]bool)
		for _, dependency := range node.After {
			if _, exists := nodes[dependency]; !exists || dependency == id || seen[dependency] {
				return fmt.Errorf("%w: invalid graph dependency", ErrInvalid)
			}
			seen[dependency] = true
		}
	}
	ready := make(map[string]bool)
	for range len(nodes) {
		for id, node := range nodes {
			complete := true
			for _, dependency := range node.After {
				complete = complete && ready[dependency]
			}
			if complete {
				ready[id] = true
			}
		}
	}
	if len(ready) != len(nodes) {
		return fmt.Errorf("%w: cyclic graph", ErrInvalid)
	}
	return nil
}

func validWriteScope(task GraphTask) error {
	if task.WriteScope == nil {
		return nil
	}
	if len(task.WriteScope) < 1 || len(task.WriteScope) > 32 || !task.AllowWrite || task.AllowDelegate {
		return fmt.Errorf("%w: a write scope needs 1..32 paths, allow_write and no allow_delegate", ErrInvalid)
	}
	for _, entry := range task.WriteScope {
		clean := path.Clean(filepath.ToSlash(entry))
		if strings.TrimSpace(entry) == "" || len(entry) > 4096 || strings.ContainsRune(entry, 0) || !utf8.ValidString(entry) ||
			filepath.IsAbs(entry) || path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("%w: write scope paths are relative and inside the workspace", ErrInvalid)
		}
	}
	return nil
}

type GraphNodeView struct {
	ID            string           `json:"id"`
	After         []string         `json:"after,omitempty"`
	TaskRequestID string           `json:"task_request_id"`
	RunID         string           `json:"run_id"`
	State         string           `json:"state"`
	Reason        string           `json:"reason,omitempty"`
	Sequence      uint64           `json:"sequence,omitempty"`
	PlanWait      *PlanLimitWait   `json:"plan_wait,omitempty"`
	SlotWait      *SlotUnavailable `json:"slot_wait,omitempty"`
	Batch         int              `json:"-"`
	Role          string           `json:"-"`
	ModelSlot     string           `json:"-"`
	WriteScope    []string         `json:"-"`
}

type GraphView struct {
	ID              string          `json:"id"`
	ParentRunID     string          `json:"parent_run_id"`
	RootRunID       string          `json:"root_run_id"`
	Request         GraphRequest    `json:"request"`
	Nodes           []GraphNodeView `json:"nodes"`
	State           string          `json:"state"`
	CancelRequested bool            `json:"cancel_requested,omitempty"`
	raw             json.RawMessage
}

func graphState(state string) bool {
	switch state {
	case "waiting", "running", "completed", "failed", "cancelled", "interrupted", "blocked":
		return true
	}
	return false
}

func (g *GraphView) UnmarshalJSON(data []byte) error {
	type fields GraphView
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: graph: %v", ErrProtocol, err)
	}
	if ValidateID(value.ID) != nil || ValidateID(value.ParentRunID) != nil || ValidateID(value.RootRunID) != nil ||
		value.Request.Validate() != nil || !graphState(value.State) || len(value.Nodes) != len(value.Request.Nodes) {
		return fmt.Errorf("%w: invalid graph receipt", ErrProtocol)
	}
	seenRuns := make(map[string]bool)
	for i, node := range value.Nodes {
		spec := value.Request.Nodes[i]
		if node.ID != spec.Task.RequestID || !slices.Equal(node.After, spec.After) ||
			ValidateID(node.RunID) != nil || seenRuns[node.RunID] || node.TaskRequestID == "" ||
			!graphState(node.State) || node.State == "completed" && node.Sequence == 0 ||
			value.State == "completed" && node.State != "completed" ||
			node.PlanWait != nil && (node.State != "waiting" || node.PlanWait.Slot == "") ||
			node.SlotWait != nil && (node.State != "waiting" || node.SlotWait.Slot == "") {
			return fmt.Errorf("%w: graph node differs from its request or outcome", ErrProtocol)
		}
		seenRuns[node.RunID] = true
		value.Nodes[i].Batch, value.Nodes[i].Role, value.Nodes[i].ModelSlot = spec.Task.Batch, spec.Task.Role, spec.Task.ModelSlot
		value.Nodes[i].WriteScope = slices.Clone(spec.Task.WriteScope)
	}
	*g = GraphView(value)
	g.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (g GraphView) MarshalJSON() ([]byte, error) {
	if len(g.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original graph record", ErrProtocol)
	}
	return g.raw, nil
}

func DecodeGraph(event Event) (GraphView, error) {
	var fields struct {
		Graph *GraphView `json:"graph"`
	}
	if err := json.Unmarshal(event.raw, &fields); err != nil {
		return GraphView{}, err
	}
	if event.Kind != "graph_submitted" || fields.Graph == nil || fields.Graph.ParentRunID != event.RunID {
		return GraphView{}, fmt.Errorf("%w: missing or mismatched graph admission", ErrProtocol)
	}
	return *fields.Graph, nil
}

type GraphProgress struct {
	GraphID  string           `json:"graph_id"`
	NodeID   string           `json:"node_id"`
	RunID    string           `json:"run_id"`
	State    string           `json:"state"`
	Reason   string           `json:"reason,omitempty"`
	Sequence uint64           `json:"sequence,omitempty"`
	PlanWait *PlanLimitWait   `json:"plan_wait,omitempty"`
	SlotWait *SlotUnavailable `json:"slot_wait,omitempty"`
}

const (
	CheckTreeUnchanged     = "unchanged"
	CheckTreeUndecidable   = "undecidable"
	GoalOutcomeUndecidable = "undecidable"
)

type CheckTreeObservation struct {
	Complete bool   `json:"complete"`
	SHA256   string `json:"sha256"`
}

type CheckTree struct {
	Before  CheckTreeObservation `json:"before"`
	After   CheckTreeObservation `json:"after"`
	Verdict string               `json:"verdict"`
}

func DecodeCheckTree(event Event) (CheckTree, error) {
	var fields struct {
		Tree *CheckTree `json:"check_tree"`
	}
	if err := json.Unmarshal(event.raw, &fields); err != nil {
		return CheckTree{}, err
	}
	tree := fields.Tree
	if event.Kind != "check_tree" || tree == nil {
		return CheckTree{}, fmt.Errorf("%w: missing check tree", ErrProtocol)
	}
	switch tree.Verdict {
	case CheckTreeUndecidable:
	case CheckTreeUnchanged:
		if !tree.Before.Complete || !tree.After.Complete || !GoalDigest(tree.Before.SHA256) ||
			tree.Before.SHA256 != tree.After.SHA256 {
			return CheckTree{}, fmt.Errorf("%w: an unchanged check tree needs two equal complete fingerprints", ErrProtocol)
		}
	default:
		return CheckTree{}, fmt.Errorf("%w: unknown check tree verdict %q", ErrProtocol, tree.Verdict)
	}
	return *tree, nil
}

func DecodeGraphProgress(event Event) (GraphProgress, error) {
	var fields struct {
		Progress *GraphProgress `json:"graph_progress"`
	}
	if err := json.Unmarshal(event.raw, &fields); err != nil {
		return GraphProgress{}, err
	}
	p := fields.Progress
	if event.Kind != "graph_progress" || p == nil || ValidateID(p.GraphID) != nil ||
		ValidateID(p.NodeID) != nil || ValidateID(p.RunID) != nil || !graphState(p.State) {
		return GraphProgress{}, fmt.Errorf("%w: invalid graph progress", ErrProtocol)
	}
	return *p, nil
}
