package protocol

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const GoalPolicyMaxBytes = 2 << 20

type GoalReference struct {
	ID          string `json:"id"`
	OperationID string `json:"operation_id"`
	Purpose     string `json:"purpose,omitempty"`
	CheckOf     string `json:"check_of,omitempty"`
}

const GoalCheckPurpose = "goal_check"

type GoalCheckCommand struct {
	Argv           []string `json:"argv"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
}

type GoalCheckOperation struct {
	RunID  string             `json:"run_id"`
	Checks []GoalCheckCommand `json:"checks"`
}

type ReviewReference struct {
	RunID        string `json:"run_id"`
	Sequence     uint64 `json:"sequence"`
	TargetSHA256 string `json:"target_sha256"`
}

func (r ReviewReference) Validate() error {
	if ValidateID(r.RunID) != nil || r.Sequence == 0 || !GoalDigest(r.TargetSHA256) {
		return fmt.Errorf("%w: exact review identity and target digest required", ErrInvalid)
	}
	return nil
}

func GoalDigest(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 32 && strings.ToLower(s) == s
}

type GoalPolicy struct {
	SHA256 string   `json:"sha256"`
	Args   []string `json:"args"`
}

type GoalLimits struct {
	Runs       int            `json:"runs"`
	ModelCalls int            `json:"model_calls"`
	Repairs    int            `json:"repairs"`
	Decisions  int            `json:"decisions"`
	Deadline   time.Time      `json:"deadline"`
	SlotTasks  map[string]int `json:"slot_tasks,omitempty"`
}

type GoalUsage struct {
	Runs       int `json:"runs"`
	ModelCalls int `json:"model_calls"`
	Repairs    int `json:"repairs"`
	Decisions  int `json:"decisions"`
}

type GoalGrants struct {
	Write       bool `json:"write"`
	Exec        bool `json:"exec"`
	MemoryWrite bool `json:"memory_write"`
}

type GoalCommandGrant struct {
	Argv []string `json:"argv"`
	Cwd  string   `json:"cwd"`
}

type GoalSpec struct {
	RequestID  string             `json:"request_id"`
	Template   Request            `json:"template"`
	Policy     GoalPolicy         `json:"policy"`
	Limits     GoalLimits         `json:"limits"`
	Grants     GoalGrants         `json:"grants"`
	Commands   []GoalCommandGrant `json:"routine_commands,omitempty"`
	ModelSlots []string           `json:"model_slots,omitempty"`
	Checkpoint json.RawMessage    `json:"checkpoint,omitempty"`
	SourceRuns []string           `json:"source_runs,omitempty"`
}

type GoalOperation struct {
	ID        string          `json:"id"`
	Kind      string          `json:"kind"`
	RequestID string          `json:"request_id"`
	Payload   json.RawMessage `json:"payload"`
	Repair    bool            `json:"repair,omitempty"`
	RunID     string          `json:"run_id,omitempty"`
	PolicySHA string          `json:"policy_sha256"`
}

type GoalOperationResult struct {
	OperationID string          `json:"operation_id"`
	Kind        string          `json:"kind"`
	Outcome     string          `json:"outcome"`
	Receipt     json.RawMessage `json:"receipt,omitempty"`
	Error       string          `json:"error,omitempty"`
	Audit       []AuditFinding  `json:"audit,omitempty"`
}

type Goal struct {
	ID              string               `json:"id"`
	Sequence        uint64               `json:"sequence"`
	ControlRevision uint64               `json:"control_revision"`
	State           string               `json:"state"`
	Reason          string               `json:"reason,omitempty"`
	CreatedAt       time.Time            `json:"created_at,omitzero"`
	UpdatedAt       time.Time            `json:"updated_at,omitzero"`
	Spec            GoalSpec             `json:"spec"`
	Intent          IntentRecord         `json:"intent"`
	Policy          GoalPolicy           `json:"policy"`
	Limits          GoalLimits           `json:"limits"`
	Grants          GoalGrants           `json:"grants"`
	Usage           GoalUsage            `json:"usage"`
	AssignedAPI     bool                 `json:"assigned_api"`
	Checkpoint      json.RawMessage      `json:"checkpoint,omitempty"`
	Operation       *GoalOperation       `json:"operation,omitempty"`
	LastResult      *GoalOperationResult `json:"last_result,omitempty"`
	UncertainRun    string               `json:"uncertain_run,omitempty"`
	ReconciledRun   string               `json:"reconciled_run,omitempty"`
	Completion      *GoalCompletion      `json:"completion,omitempty"`
	Memory          *GoalMemoryReport    `json:"memory,omitempty"`
	Progress        *GoalProgress        `json:"progress,omitempty"`
	PlanWait        *PlanLimitWait       `json:"plan_wait,omitempty"`
	SlotWait        *SlotUnavailable     `json:"slot_wait,omitempty"`
	Notes           []GoalNote           `json:"notes,omitempty"`
}

type GoalNote struct {
	ControlRevision uint64    `json:"control_revision"`
	Text            string    `json:"text"`
	Time            time.Time `json:"time"`
}

type GoalPolicyInput struct {
	Version    int    `json:"version"`
	CoreSocket string `json:"core_socket"`
	Goal       Goal   `json:"goal"`
}

type GoalDecision struct {
	Sequence     uint64          `json:"sequence"`
	PolicySHA    string          `json:"policy_sha256"`
	Checkpoint   json.RawMessage `json:"checkpoint,omitempty"`
	Kind         string          `json:"kind"`
	Payload      json.RawMessage `json:"payload"`
	Repair       bool            `json:"repair,omitempty"`
	FailedChecks []CheckRef      `json:"failed_checks,omitempty"`
	AdviceRuns   []string        `json:"advice_runs,omitempty"`
}

type GoalProgress struct {
	Checkpoints int         `json:"checkpoints"`
	At          string      `json:"at_operation_id,omitempty"`
	Workspace   string      `json:"workspace_sha256,omitempty"`
	Evidence    string      `json:"evidence_sha256,omitempty"`
	Failed      []GoalCheck `json:"failed_checks,omitempty"`
	Stalled     int         `json:"stalled,omitempty"`
	Stop        string      `json:"stop,omitempty"`
	Advised     []GoalCheck `json:"advised_checks,omitempty"`
	AdviceRuns  []string    `json:"advice_runs,omitempty"`
}

type GoalCheck struct {
	Argv       []string `json:"argv"`
	CWD        string   `json:"cwd"`
	FirstError string   `json:"first_error,omitempty"`
}

const (
	GoalStopRepeatedFailure     = "repeated_failure"
	GoalStopNoProgress          = "no_progress"
	GoalStopBeyondIntent        = "beyond_intent"
	GoalStopConsequentialAction = "consequential_action"
	GoalStopPolicyError         = "policy_error"
)

type GoalReceiptReference struct {
	RunID    string `json:"run_id"`
	Sequence uint64 `json:"sequence"`
	SHA256   string `json:"sha256"`
}

type GoalDefinitionOperation struct {
	Change IntentChange         `json:"change"`
	Source GoalReceiptReference `json:"source"`
}

type GoalReviewOperation struct {
	RunID  string     `json:"run_id"`
	Checks []CheckRef `json:"checks"`
}

type GoalAcceptOperation struct {
	RunID            string `json:"run_id"`
	ReviewSequence   uint64 `json:"review_sequence"`
	ComparisonRunID  string `json:"comparison_run_id"`
	ContinueToFinish bool   `json:"continue_to_finish,omitempty"`
}

type GoalCompletion struct {
	Finish       GoalFinishOperation `json:"finish"`
	PolicySHA256 string              `json:"policy_sha256"`
	Reason       string              `json:"reason,omitempty"`
}

type GoalFinishOperation struct {
	RunID              string `json:"run_id"`
	AcceptanceSequence uint64 `json:"acceptance_sequence"`
	ComparisonRunID    string `json:"comparison_run_id"`
	MemoryState        string `json:"memory_state,omitempty"`
	MemoryReason       string `json:"memory_reason,omitempty"`
}

type GoalHoldOperation struct {
	Reason     string `json:"reason"`
	Incomplete bool   `json:"incomplete,omitempty"`
	Code       string `json:"code,omitempty"`
}
