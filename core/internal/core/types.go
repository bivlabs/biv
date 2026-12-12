package core

import (
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/present/plainwords"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/runstate"
	"github.com/bivlabs/biv/core/internal/skills"
	"github.com/bivlabs/biv/core/internal/vcs"
	"github.com/bivlabs/biv/core/protocol"
)

type RunID = runstate.RunID
type SessionID = runstate.SessionID
type State string

const (
	Running     State = "running"
	Completed   State = "completed"
	Failed      State = "failed"
	Cancelled   State = "cancelled"
	Interrupted State = "interrupted"
	NeedsAnswer State = "needs_answer"
	AnswerReady State = "answer_ready"
)

var (
	ErrNotFound          = errors.New("run not found")
	ErrConflict          = errors.New("run conflict")
	ErrInvalid           = runstate.ErrInvalid
	ErrWorkspaceTooBroad = errors.New("workspace too broad")
	ErrClosed            = runstate.ErrClosed
	safeID               = regexp.MustCompile(runstate.IDPattern)
)

const MaxOutputTokens = 1 << 20

const (
	RunTurnsMax       = 1000
	RunTimeoutDefault = 21600
	RunTimeoutMax     = 86400
	RunRetriesMax     = 5
)

func (r Request) TurnBound() int {
	if r.MaxTurns == 0 {
		return RunTurnsMax
	}
	return r.MaxTurns
}

func (r Request) TimeoutSeconds() int {
	if r.Timeout == 0 {
		return RunTimeoutDefault
	}
	return r.Timeout
}

type Run struct {
	Attendance            protocol.Attendance       `json:"attendance,omitempty"`
	DisplayLanguage       string                    `json:"-"`
	RequestedReads        int                       `json:"requested_reads,omitempty"`
	SubmittedHelperBudget *turnpolicy.HelperBudget  `json:"submitted_helper_budget,omitempty"`
	ScaledHelpers         *turnpolicy.ScaledHelpers `json:"scaled_helpers,omitempty"`
	ExecutionPath         *string                   `json:"execution_path,omitempty"`
	ID                    RunID                     `json:"id"`
	SessionID             SessionID                 `json:"session_id"`
	SessionIndex          int                       `json:"session_index"`
	State                 State                     `json:"state"`
	Request               Request                   `json:"request"`
	CreatedAt             time.Time                 `json:"created_at"`
	UpdatedAt             time.Time                 `json:"updated_at"`
	Error                 string                    `json:"error,omitempty"`
	Failure               *RunFailure               `json:"failure,omitempty"`
	Progress              *StopProgress             `json:"stop_progress,omitempty"`
	Sequence              uint64                    `json:"sequence"`
	ParentRunID           RunID                     `json:"parent_run_id,omitempty"`
	RootRunID             RunID                     `json:"root_run_id,omitempty"`
	TeamID                string                    `json:"team_id,omitempty"`
	Depth                 int                       `json:"depth,omitempty"`
	DeadlineAt            *time.Time                `json:"deadline_at,omitempty"`
	TaskRequest           *TaskRequest              `json:"task_request,omitempty"`
	Name                  string                    `json:"name,omitempty"`
	Origin                string                    `json:"origin,omitempty"`
}

type Event struct {
	ReplyWords        *plainwords.Notes      `json:"reply_words,omitempty"`
	RoundDebit        *turnpolicy.RoundDebit `json:"round_debit,omitempty"`
	Mutation          *MutationRecord        `json:"mutation,omitempty"`
	Sequence          uint64                 `json:"sequence"`
	RunID             RunID                  `json:"run_id"`
	Kind              string                 `json:"kind"`
	Time              time.Time              `json:"time"`
	Run               *Run                   `json:"run,omitempty"`
	Text              string                 `json:"text,omitempty"`
	Message           *provider.Message      `json:"message,omitempty"`
	ToolCall          *provider.ToolCall     `json:"tool_call,omitempty"`
	Usage             *provider.Usage        `json:"usage,omitempty"`
	PlanReading       *PlanReading           `json:"plan_reading,omitempty"`
	ModelRequest      *ModelRequest          `json:"model_request,omitempty"`
	ModelMetrics      *ModelMetrics          `json:"model_metrics,omitempty"`
	ModelWait         *ModelWait             `json:"model_wait,omitempty"`
	Purpose           string                 `json:"purpose,omitempty"`
	Context           *ContextCheck          `json:"context,omitempty"`
	Prefix            *ContextPrefix         `json:"prefix,omitempty"`
	Checkpoint        *ContextCheckpoint     `json:"checkpoint,omitempty"`
	Instruction       *Instruction           `json:"instruction,omitempty"`
	Process           *processes.Record      `json:"process,omitempty"`
	Recovery          *RecoveryDecision      `json:"recovery,omitempty"`
	ModelInfo         *provider.ModelInfo    `json:"model_info,omitempty"`
	ModelWindow       *ModelWindow           `json:"model_window,omitempty"`
	TaskResult        *TaskResult            `json:"task_result,omitempty"`
	TaskMessage       *TaskMessage           `json:"task_message,omitempty"`
	Team              *TeamReceipt           `json:"team,omitempty"`
	Graph             *GraphView             `json:"graph,omitempty"`
	GraphProgress     *GraphProgress         `json:"graph_progress,omitempty"`
	GraphAdmission    *GraphAdmissionFailure `json:"graph_admission,omitempty"`
	Memory            *MemoryProjection      `json:"memory,omitempty"`
	Bundle            *MemoryBundle          `json:"bundle,omitempty"`
	Gate              *GateRecall            `json:"gate,omitempty"`
	Compaction        *MemoryCompaction      `json:"compaction,omitempty"`
	Workspace         *evidence.Observation  `json:"workspace,omitempty"`
	WorkspaceOrigin   *WorkspaceOrigin       `json:"workspace_origin,omitempty"`
	Command           *CommandEvidence       `json:"command,omitempty"`
	File              *FileWriteEvidence     `json:"file,omitempty"`
	Review            *ReviewRecord          `json:"review,omitempty"`
	Acceptance        *AcceptanceRecord      `json:"acceptance,omitempty"`
	Skills            []skills.Document      `json:"skills,omitempty"`
	SkillSelection    *SkillSelection        `json:"skill_selection,omitempty"`
	LanguageServers   []lsp.Server           `json:"language_servers,omitempty"`
	Approval          *ApprovalRequest       `json:"approval,omitempty"`
	ApprovalDecision  *ApprovalDecision      `json:"approval_decision,omitempty"`
	Action            *ActionRecord          `json:"action,omitempty"`
	Question          *QuestionRequest       `json:"question,omitempty"`
	Answer            *QuestionAnswer        `json:"answer,omitempty"`
	Assumption        *decisions.Assumption  `json:"assumption,omitempty"`
	RecalledChoice    string                 `json:"recalled_choice,omitempty"`
	Hold              *decisions.HoldRecord  `json:"hold,omitempty"`
	SessionLabel      *SessionLabelChange    `json:"session_label,omitempty"`
	LSPEditReview     *LSPEditReview         `json:"lsp_edit_review,omitempty"`
	LSPEditReceipt    *LSPEditReceipt        `json:"lsp_edit_receipt,omitempty"`
	Intent            *intents.Record        `json:"intent,omitempty"`
	Proposal          *ProposalReport        `json:"proposal,omitempty"`
	SourceRead        *SourceRead            `json:"source_read,omitempty"`
	BrowserRead       *BrowserRead           `json:"browser_read,omitempty"`
	BrowserCapability *BrowserCapability     `json:"browser_capability,omitempty"`
	BrowserAction     *BrowserAction         `json:"browser_action,omitempty"`
	WorkspaceEntry    *WorkspaceInspection   `json:"workspace_entry,omitempty"`
	ReadReuse         *ReadReuse             `json:"read_reuse,omitempty"`
	RouteChange       *RouteChange           `json:"route_change,omitempty"`
	StateDrop         *ProviderStateDrop     `json:"provider_state_drop,omitempty"`
	Withdrawal        *InputWithdrawal       `json:"withdrawal,omitempty"`
	ToolPreview       *ToolPreview           `json:"tool_preview,omitempty"`
	ToolFold          *ToolResultFold        `json:"tool_result_fold,omitempty"`
	CommandOutput     *CommandOutput         `json:"command_output,omitempty"`
	Owner             *OwnerMark             `json:"owner,omitempty"`
	Trials            *TrialsSettled         `json:"trials,omitempty"`
	CheckTree         *CheckTree             `json:"check_tree,omitempty"`
	Audit             *CompletionAudit       `json:"audit,omitempty"`
	Redaction         *EventRedaction        `json:"redaction,omitempty"`
	raw               json.RawMessage

	OutputChunk    *CommandOutputChunk    `json:"output_chunk,omitempty"`
	OutputManifest *CommandOutputManifest `json:"output_manifest,omitempty"`

	Brief             *looprules.Brief             `json:"brief,omitempty"`
	LoopPlan          *LoopPlan                    `json:"loop_plan,omitempty"`
	Todo              []looprules.Todo             `json:"todo,omitzero"`
	ManifestNudge     bool                         `json:"manifest_nudge,omitempty"`
	ResearchSummary   *ResearchSummary             `json:"research_summary,omitempty"`
	BriefResearch     *BriefResearch               `json:"brief_research,omitempty"`
	ResearchRead      *ResearchRead                `json:"research_read,omitempty"`
	ResearchWaiver    looprules.Waiver             `json:"research_waiver,omitempty"`
	ReadsLent         int                          `json:"reads_lent,omitempty"`
	CompletionVerdict *looprules.CompletionVerdict `json:"completion_verdict,omitempty"`
	SavePoint         *SavePoint                   `json:"save_point,omitempty"`
	TurnRange         *TurnRange                   `json:"turn_range,omitempty"`
	TurnUndo          *TurnUndo                    `json:"turn_undo,omitempty"`
	WorkingCopy       *vcs.WorkCopy                `json:"working_copy,omitempty"`

	Extension    *protocol.ExtensionNotice `json:"extension,omitempty"`
	Computer     *protocol.ComputerNotice  `json:"computer,omitempty"`
	PicturesKept *protocol.PicturesKept    `json:"pictures_kept,omitempty"`
}

type LoopPlan struct {
	Size          looprules.Size `json:"size"`
	MinTodos      int            `json:"min_todos"`
	NeedsPlanPage bool           `json:"needs_plan_page"`
}

type ResearchRead struct {
	ResultSequence uint64   `json:"result_sequence"`
	ToolCallID     string   `json:"tool_call_id"`
	Tool           string   `json:"tool"`
	URLs           []string `json:"urls,omitempty"`
	Topic          string   `json:"topic,omitempty"`
	Error          string   `json:"error,omitempty"`
}

type SavePoint struct {
	Root       string   `json:"root,omitempty"`
	Branch     string   `json:"branch,omitempty"`
	Head       string   `json:"head,omitempty"`
	Created    bool     `json:"created,omitempty"`
	UserCommit string   `json:"user_commit,omitempty"`
	LeftOut    []string `json:"left_out,omitempty"`
	Notice     string   `json:"notice,omitempty"`
	Keep       string   `json:"keep,omitempty"`
	Name       string   `json:"name,omitempty"`
	At         string   `json:"at,omitempty"`
}

type TurnRange struct {
	Attributed     bool       `json:"attributed,omitempty"`
	Reason         vcs.Reason `json:"reason,omitempty"`
	Start          string     `json:"start"`
	End            string     `json:"end"`
	Subject        string     `json:"subject,omitempty"`
	Branch         string     `json:"branch,omitempty"`
	Commits        int        `json:"commits"`
	Files          []string   `json:"files,omitempty"`
	LeftOut        []string   `json:"left_out,omitempty"`
	Notice         string     `json:"notice,omitempty"`
	TrailerMatches []string   `json:"trailer_matches,omitempty"`
	Copies         []vcs.Kept `json:"copies,omitempty"`
}

type TurnUndo struct {
	Reason    vcs.Reason `json:"reason,omitempty"`
	Target    RunID      `json:"target"`
	Commit    string     `json:"commit,omitempty"`
	Files     []string   `json:"files,omitempty"`
	Conflicts []string   `json:"conflicts,omitempty"`
	Choices   []string   `json:"choices,omitempty"`
	Notice    string     `json:"notice,omitempty"`
	Branches  []string   `json:"branches,omitempty"`
}

func (e *Event) UnmarshalJSON(data []byte) error {
	type wire Event
	var value wire
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*e = Event(value)
	e.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (e Event) MarshalJSON() ([]byte, error) {
	if len(e.raw) != 0 {
		return e.raw, nil
	}
	type wire Event
	return json.Marshal(wire(e))
}

type MutationRecord struct {
	Key         string             `json:"key"`
	Digest      string             `json:"digest"`
	Reservation *ReservationOrigin `json:"reservation,omitempty"`
}
type ReservationOrigin struct {
	Session   SessionID `json:"session"`
	CreatedAt time.Time `json:"created_at"`
	Key       string    `json:"key"`
	Digest    string    `json:"digest"`
	Name      string    `json:"-"`
	Origin    string    `json:"-"`
}
