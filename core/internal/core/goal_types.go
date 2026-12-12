package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/goals"
	"github.com/bivlabs/biv/core/internal/goals/progress"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/policy"
	"github.com/bivlabs/biv/core/internal/provider"
)

type GoalState string

const (
	GoalActive     GoalState = "active"
	GoalHeld       GoalState = "held"
	GoalPaused     GoalState = "paused"
	GoalComplete   GoalState = "complete"
	GoalStopped    GoalState = "stopped"
	GoalIncomplete GoalState = "incomplete"
)

var (
	ErrGoalNotFound = errors.New("goal not found")
	ErrGoalBudget   = errors.New("goal budget exhausted")
)

type GoalLimits = progress.Limits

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
	Policy     policy.Selection   `json:"policy"`
	Limits     GoalLimits         `json:"limits"`
	Grants     GoalGrants         `json:"grants"`
	Commands   []GoalCommandGrant `json:"routine_commands,omitempty"`
	ModelSlots []string           `json:"model_slots,omitempty"`
	Checkpoint json.RawMessage    `json:"checkpoint,omitempty"`
	SourceRuns []RunID            `json:"source_runs,omitempty"`
}

type Goal struct {
	ID              string               `json:"id"`
	Sequence        uint64               `json:"sequence"`
	ControlRevision uint64               `json:"control_revision"`
	State           GoalState            `json:"state"`
	Reason          string               `json:"reason,omitempty"`
	CreatedAt       time.Time            `json:"created_at"`
	UpdatedAt       time.Time            `json:"updated_at"`
	Spec            GoalSpec             `json:"spec"`
	Intent          intents.Record       `json:"intent"`
	Policy          policy.Selection     `json:"policy"`
	Limits          GoalLimits           `json:"limits"`
	Grants          GoalGrants           `json:"grants"`
	Usage           GoalUsage            `json:"usage"`
	AssignedAPI     bool                 `json:"assigned_api"`
	Checkpoint      json.RawMessage      `json:"checkpoint,omitempty"`
	Operation       *GoalOperation       `json:"operation,omitempty"`
	LastResult      *GoalOperationResult `json:"last_result,omitempty"`
	UncertainRun    RunID                `json:"uncertain_run,omitempty"`
	ReconciledRun   RunID                `json:"reconciled_run,omitempty"`
	Completion      *GoalCompletion      `json:"completion,omitempty"`
	Memory          *GoalMemoryReport    `json:"memory,omitempty"`
	Progress        *GoalProgress        `json:"progress,omitempty"`
	PlanWait        *PlanLimitWait       `json:"plan_wait,omitempty"`
	SlotWait        *SlotUnavailable     `json:"slot_wait,omitempty"`
	Notes           []GoalNote           `json:"notes,omitempty"`
}

type GoalNote struct {
	ControlRevision uint64     `json:"control_revision"`
	Text            string     `json:"text"`
	Time            time.Time  `json:"time"`
	Owner           *OwnerMark `json:"owner,omitempty"`
}

const MaxGoalNotes = 64

type GoalOperation struct {
	ID        string          `json:"id"`
	Kind      string          `json:"kind"`
	RequestID string          `json:"request_id"`
	Payload   json.RawMessage `json:"payload"`
	Repair    bool            `json:"repair,omitempty"`
	RunID     RunID           `json:"run_id,omitempty"`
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

type GoalReference struct {
	ID          string `json:"id"`
	OperationID string `json:"operation_id"`
	Purpose     string `json:"purpose,omitempty"`
	CheckOf     RunID  `json:"check_of,omitempty"`
}

type ReviewReference struct {
	RunID        RunID  `json:"run_id"`
	Sequence     uint64 `json:"sequence"`
	TargetSHA256 string `json:"target_sha256"`
}

type GoalPolicyInput struct {
	Version    int    `json:"version"`
	CoreSocket string `json:"core_socket"`
	Goal       Goal   `json:"goal"`
}

type GoalReceiptReference = goals.ReceiptReference

type GoalDefinitionOperation struct {
	Change intents.Change       `json:"change"`
	Source GoalReceiptReference `json:"source"`
}

type GoalReviewOperation struct {
	RunID  RunID      `json:"run_id"`
	Checks []CheckRef `json:"checks"`
}

type GoalAcceptOperation struct {
	RunID            RunID  `json:"run_id"`
	ReviewSequence   uint64 `json:"review_sequence"`
	ComparisonRunID  RunID  `json:"comparison_run_id"`
	ContinueToFinish bool   `json:"continue_to_finish,omitempty"`
}

type GoalFinishOperation struct {
	RunID              RunID  `json:"run_id"`
	AcceptanceSequence uint64 `json:"acceptance_sequence"`
	ComparisonRunID    RunID  `json:"comparison_run_id"`
	MemoryState        string `json:"memory_state,omitempty"`
	MemoryReason       string `json:"memory_reason,omitempty"`
}

type GoalHoldOperation struct {
	Reason     string `json:"reason"`
	Incomplete bool   `json:"incomplete,omitempty"`
	Code       string `json:"code,omitempty"`
}

type GoalCheckCommand struct {
	Argv           []string `json:"argv"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
}

type GoalCheckOperation struct {
	RunID  RunID              `json:"run_id"`
	Checks []GoalCheckCommand `json:"checks"`
}

type GoalChange struct {
	RequestID        string             `json:"request_id"`
	ExpectedControl  uint64             `json:"expected_control_revision"`
	Action           string             `json:"action"`
	Reason           string             `json:"reason,omitempty"`
	Intent           *intents.Reference `json:"intent,omitempty"`
	Limits           *GoalLimits        `json:"limits,omitempty"`
	Grants           *GoalGrants        `json:"grants,omitempty"`
	Policy           *policy.Selection  `json:"policy,omitempty"`
	ReconciledRun    RunID              `json:"reconciled_run,omitempty"`
	RecoveryReviewID GoalRecoveryID     `json:"recovery_review_id,omitempty"`
	OwnerInput       *OwnerInput        `json:"owner_input,omitempty"`
}

type GoalSpend struct {
	RequestID   string `json:"request_id"`
	Resource    string `json:"resource"`
	RunID       RunID  `json:"run_id,omitempty"`
	OperationID string `json:"operation_id,omitempty"`
}

type GoalDecision struct {
	Sequence     uint64          `json:"sequence"`
	PolicySHA    string          `json:"policy_sha256"`
	Checkpoint   json.RawMessage `json:"checkpoint,omitempty"`
	Kind         string          `json:"kind"`
	Payload      json.RawMessage `json:"payload"`
	Repair       bool            `json:"repair,omitempty"`
	FailedChecks []CheckRef      `json:"failed_checks,omitempty"`
	AdviceRuns   []RunID         `json:"advice_runs,omitempty"`
}

type GoalEvent struct {
	Version              int                       `json:"version"`
	Sequence             uint64                    `json:"sequence"`
	GoalID               string                    `json:"goal_id"`
	Kind                 string                    `json:"kind"`
	Time                 time.Time                 `json:"time"`
	Goal                 *Goal                     `json:"goal,omitempty"`
	Change               *GoalChange               `json:"change,omitempty"`
	Decision             json.RawMessage           `json:"decision,omitempty"`
	Invocation           *policy.Result            `json:"invocation,omitempty"`
	Result               *GoalOperationResult      `json:"result,omitempty"`
	Spend                *GoalSpend                `json:"spend,omitempty"`
	Actor                string                    `json:"actor,omitempty"`
	Human                string                    `json:"human_identity,omitempty"`
	Recovery             *goalRecoveryRecord       `json:"recovery,omitempty"`
	RecoveryInvalidation *goalRecoveryInvalidation `json:"recovery_invalidation,omitempty"`
	RecoveryReviewRef    *GoalRecoveryRef          `json:"recovery_review_ref,omitempty"`
	raw                  json.RawMessage
}

func (e *GoalEvent) UnmarshalJSON(data []byte) error {
	type fields GoalEvent
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*e = GoalEvent(value)
	e.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (e GoalEvent) MarshalJSON() ([]byte, error) {
	if len(e.raw) != 0 {
		return e.raw, nil
	}
	type fields GoalEvent
	return json.Marshal(fields(e))
}

func (g Goal) usableRoute() bool {
	return g.Spec.Template.Auth == provider.OAuth || g.AssignedAPI
}

const memoryReflectionPurpose = "memory_reflection"

type GoalMemoryTarget struct {
	memory.Key
	Revision uint64 `json:"revision"`
	SHA256   string `json:"sha256"`
}

type GoalReflectOperation struct {
	Request Request            `json:"request"`
	Targets []GoalMemoryTarget `json:"targets"`
	Sources []memory.Source    `json:"sources"`
	AAR     bool               `json:"aar,omitempty"`
}

type GoalRememberOperation struct {
	ReflectionRunID RunID                   `json:"reflection_run_id"`
	Source          GoalReceiptReference    `json:"source"`
	Changes         []memory.ProposedChange `json:"changes"`
}

type GoalMemoryItem struct {
	memory.Key
	RequestID string              `json:"request_id"`
	State     string              `json:"state"`
	Status    string              `json:"status,omitempty"`
	Revision  uint64              `json:"revision,omitempty"`
	Error     string              `json:"error,omitempty"`
	Rule      string              `json:"rule,omitempty"`
	Self      *MemorySelfDecision `json:"self,omitempty"`
}

type GoalMemoryReport struct {
	State                 string                `json:"state"`
	Reason                string                `json:"reason,omitempty"`
	ReflectionOperationID string                `json:"reflection_operation_id,omitempty"`
	ReflectionRunID       RunID                 `json:"reflection_run_id,omitempty"`
	OperationID           string                `json:"operation_id,omitempty"`
	PolicySHA256          string                `json:"policy_sha256,omitempty"`
	Items                 []GoalMemoryItem      `json:"items,omitempty"`
	AAR                   *memory.AAR           `json:"aar,omitempty"`
	AARError              *GoalMemoryAARError   `json:"aar_error,omitempty"`
	Counts                *MemoryDecisionCounts `json:"counts,omitempty"`
	Rule                  string                `json:"rule,omitempty"`
}

type GoalMemoryAARError struct {
	Rule    string `json:"rule"`
	Section string `json:"section"`
	Check   string `json:"check"`
}

func normalizeGoalDecision(goal Goal, decision GoalDecision) (GoalOperation, error) {
	if decision.Sequence != goal.Sequence || decision.PolicySHA != goal.Policy.SHA256 ||
		len(decision.Checkpoint) > 64<<10 || decision.Repair && decision.Kind != "submit" {
		return GoalOperation{}, fmt.Errorf("%w: policy decision does not match its input", ErrInvalid)
	}
	if len(decision.FailedChecks) > 0 && !decision.Repair || len(decision.FailedChecks) > 32 {
		return GoalOperation{}, fmt.Errorf("%w: only a repair cites failed checks, at most 32", ErrInvalid)
	}
	if decision.Repair && goal.Usage.Repairs >= goal.Limits.Repairs {
		return GoalOperation{}, ErrGoalBudget
	}
	key := goals.Key("operation", goal.ID, fmt.Sprint(decision.Sequence))
	op := GoalOperation{ID: key, Kind: decision.Kind, RequestID: key,
		Payload: decision.Payload, Repair: decision.Repair, PolicySHA: goal.Policy.SHA256}
	if goal.Completion != nil && decision.Kind != "reflect" && decision.Kind != "remember" && decision.Kind != "finish" {
		return GoalOperation{}, fmt.Errorf("%w: accepted completion only permits memory maintenance or finish", ErrInvalid)
	}
	var err error
	switch decision.Kind {
	case "submit":
		var request Request
		if err = decodeRunTool(decision.Payload, &request); err != nil {
			break
		}
		request.RequestID = op.RequestID
		request.Goal = &GoalReference{ID: goal.ID, OperationID: op.ID}
		request, err = normalizeGoalSubmission(goal, request)
		if err == nil {
			op.Payload, err = json.Marshal(request)
		}
	case "check":
		var check GoalCheckOperation
		if err = decodeRunTool(decision.Payload, &check); err != nil {
			break
		}
		var request Request
		if request, err = goalCheckRequest(goal, op, check); err == nil {
			op.Payload, err = json.Marshal(request)
		}
	case "define":
		var definition GoalDefinitionOperation
		err = decodeRunTool(decision.Payload, &definition)
		if err == nil {
			definition.Change.RequestID = op.RequestID
			op.Payload, err = json.Marshal(definition)
		}
	case "review":
		var review GoalReviewOperation
		err = decodeRunTool(decision.Payload, &review)
	case "accept":
		var acceptance GoalAcceptOperation
		err = decodeRunTool(decision.Payload, &acceptance)
	case "finish":
		var finish GoalFinishOperation
		err = decodeRunTool(decision.Payload, &finish)
		if err == nil && (finish.MemoryState != "" || finish.MemoryReason != "") &&
			(finish.MemoryState != "skipped" && finish.MemoryState != "failed" ||
				strings.TrimSpace(finish.MemoryReason) == "" || len(finish.MemoryReason) > 4096 ||
				!utf8.ValidString(finish.MemoryReason) || strings.ContainsRune(finish.MemoryReason, 0)) {
			err = fmt.Errorf("%w: finish may report only a bounded memory skip or failure", ErrInvalid)
		}
		if err == nil && goal.Completion != nil {
			accepted := goal.Completion.Finish
			if finish.RunID != accepted.RunID || finish.AcceptanceSequence != accepted.AcceptanceSequence ||
				finish.ComparisonRunID != accepted.ComparisonRunID {
				err = fmt.Errorf("%w: finish differs from the recorded accepted completion", ErrConflict)
			}
		}
	case "reflect":
		var reflection GoalReflectOperation
		if err = decodeRunTool(decision.Payload, &reflection); err == nil {
			reflection.Request, err = normalizeGoalReflection(goal, op, reflection.Request, reflection.AAR)
			if err == nil {
				op.Payload, err = json.Marshal(reflection)
			}
		}
	case "remember":
		var remember GoalRememberOperation
		err = decodeRunTool(decision.Payload, &remember)
	case "hold":
		var hold GoalHoldOperation
		err = decodeRunTool(decision.Payload, &hold)
		if err == nil && (strings.TrimSpace(hold.Reason) == "" || len(hold.Reason) > 4096 ||
			!utf8.ValidString(hold.Reason) || strings.ContainsRune(hold.Reason, 0)) {
			err = fmt.Errorf("%w: hold requires a bounded reason", ErrInvalid)
		}
		if err == nil && hold.Code != "" && !slices.Contains(goalHoldCodes, hold.Code) {
			err = fmt.Errorf("%w: a hold code must be one of %s", ErrInvalid, strings.Join(goalHoldCodes, ", "))
		}
	default:
		err = fmt.Errorf("%w: unsupported goal operation", ErrInvalid)
	}
	if err != nil {
		return GoalOperation{}, err
	}
	return op, nil
}

func normalizeGoalSubmission(goal Goal, request Request) (Request, error) {
	slotRun := request.ModelSlot != ""
	if slotRun && !slices.Contains(goal.Spec.ModelSlots, request.ModelSlot) {
		return Request{}, fmt.Errorf("%w: model slot %q is not one this goal may use", ErrConflict, request.ModelSlot)
	}
	if !slotRun {
		if request.AuthBindingID != "" && request.AuthBindingID != goal.Spec.Template.AuthBindingID {
			return Request{}, fmt.Errorf("%w: policy changed the goal account binding", ErrConflict)
		}
		request.AuthBindingID = goal.Spec.Template.AuthBindingID
	}
	if request.ClientID != "" && request.ClientID != goal.Spec.Template.ClientID {
		return Request{}, fmt.Errorf("%w: policy changed the goal's client", ErrConflict)
	}
	request.ClientID = goal.Spec.Template.ClientID
	parsed, err := ParseRequest(request)
	if err != nil {
		return Request{}, err
	}
	if parsed.AutoSkills == nil {
		parsed.AutoSkills = cloneAutoSkills(goal.Spec.Template.AutoSkills)
	}
	allowed := goal.Spec.Template
	allowed.RequestID, allowed.Goal = parsed.RequestID, parsed.Goal
	allowed.Prompt, allowed.Instructions, allowed.Mode = parsed.Prompt, parsed.Instructions, parsed.Mode
	allowed.SessionID = parsed.SessionID
	allowed.SourceRunID, allowed.SourceSequence = parsed.SourceRunID, parsed.SourceSequence
	allowed.ReviewReference, allowed.ObserveWorkspace = parsed.ReviewReference, parsed.ObserveWorkspace
	allowed.ReuseReads, allowed.SourceContext = parsed.ReuseReads, parsed.SourceContext
	allowed.MemoryQuery, allowed.MemoryGate = parsed.MemoryQuery, parsed.MemoryGate
	pin := goal.Intent.Reference()
	allowed.Intent = &pin
	allowed.AllowWrite, allowed.AllowExec = parsed.AllowWrite, parsed.AllowExec
	allowed.AllowMemoryWrite = parsed.AllowMemoryWrite
	if parsed.Mode == "plan" {
		allowed.Evidence = nil
	}
	if slotRun {
		allowed.ModelSlot = parsed.ModelSlot
		allowed.Provider, allowed.Auth, allowed.Model = "", "", ""
		allowed.Reasoning, allowed.AuthBindingID = provider.Reasoning{}, ""
	}
	if !reflect.DeepEqual(parsed, allowed) || parsed.AllowWrite && !goal.Grants.Write ||
		parsed.AllowExec && !goal.Grants.Exec ||
		parsed.AllowMemoryWrite && (!goal.Grants.MemoryWrite || !goal.Spec.Template.AllowMemoryWrite) {
		return Request{}, fmt.Errorf("%w: policy changed the goal template, scope, intent or grants", ErrConflict)
	}
	return parsed, nil
}
