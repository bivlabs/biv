package core

import (
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/skills"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

type LoopRequest = protocol.LoopRequest

type Request struct {
	RequestID           string                 `json:"request_id"`
	WorkDisposition     WorkDispositionRequest `json:"work_disposition,omitzero"`
	Loop                LoopRequest            `json:"loop,omitzero"`
	RefreshExtTools     bool                   `json:"refresh_ext_tools,omitempty"`
	ClientID            string                 `json:"client_id,omitempty"`
	AgentClient         bool                   `json:"agent_client,omitempty"`
	PrivateValues       bool                   `json:"-"`
	SessionID           SessionID              `json:"session_id,omitempty"`
	Provider            provider.Name          `json:"provider"`
	Auth                provider.AuthMode      `json:"auth"`
	AuthBindingID       string                 `json:"auth_binding_id,omitempty"`
	Model               string                 `json:"model"`
	Prompt              string                 `json:"prompt"`
	Images              []images.Ref           `json:"images,omitempty"`
	ShellResults        []string               `json:"shell_results,omitempty"`
	ModelSlot           string                 `json:"model_slot,omitempty"`
	ModelChoice         *ModelChoice           `json:"model_choice,omitempty"`
	TaskModelSlots      map[string]int         `json:"task_model_slots,omitempty"`
	Research            bool                   `json:"research,omitempty"`
	Browser             *browser.Policy        `json:"browser,omitempty"`
	ObserveWorkspace    bool                   `json:"observe_workspace,omitempty"`
	ReuseReads          bool                   `json:"reuse_reads,omitempty"`
	SourceContext       bool                   `json:"source_context,omitempty"`
	Instructions        string                 `json:"instructions,omitempty"`
	Workspace           string                 `json:"workspace"`
	ExecutionPath       *string                `json:"execution_path,omitempty"`
	Mode                string                 `json:"mode"`
	AllowWrite          bool                   `json:"allow_write"`
	AllowExec           bool                   `json:"allow_exec"`
	Investigation       bool                   `json:"investigation,omitempty"`
	MaxTurns            int                    `json:"max_turns"`
	MaxTokens           int                    `json:"max_tokens"`
	Reasoning           provider.Reasoning     `json:"reasoning,omitzero"`
	Timeout             int                    `json:"timeout_seconds"`
	Cache               provider.CachePolicy   `json:"cache,omitempty"`
	ContextBytes        int                    `json:"context_bytes,omitempty"`
	CompactAtTokens     int64                  `json:"compact_at_tokens,omitempty"`
	Compact             bool                   `json:"compact,omitempty"`
	CompactionMaxTokens int                    `json:"compaction_max_tokens,omitempty"`
	Compaction          string                 `json:"compaction,omitempty"`
	CompactionReserve   int64                  `json:"compaction_reserve_tokens,omitempty"`
	CompactionKeep      int64                  `json:"compaction_keep_tokens,omitempty"`
	ContextWindowTokens int64                  `json:"context_window_tokens,omitempty"`
	ContextMarginTokens int64                  `json:"context_margin_tokens,omitempty"`
	MaxRetries          int                    `json:"max_retries,omitempty"`
	ModelLimits         bool                   `json:"model_limits,omitempty"`
	MaxTasks            int                    `json:"max_tasks,omitempty"`
	TaskTurns           int                    `json:"task_turns,omitempty"`
	MemoryScope         string                 `json:"memory_scope,omitempty"`
	MemoryMode          memory.ControlMode     `json:"memory_mode,omitempty"`
	MemoryExtraction    *MemoryExtraction      `json:"memory_extraction,omitempty"`
	MemoryQuery         string                 `json:"memory_query,omitempty"`
	MemoryTypes         []string               `json:"memory_types,omitempty"`
	IdentityDefault     string                 `json:"identity_default,omitempty"`
	AllowMemoryWrite    bool                   `json:"allow_memory_write,omitempty"`
	SourceRunID         RunID                  `json:"source_run_id,omitempty"`
	SourceSequence      uint64                 `json:"source_sequence,omitempty"`
	Evidence            *evidence.Scope        `json:"evidence,omitempty"`
	Skills              []skills.Ref           `json:"skills,omitempty"`
	AutoSkills          *AutoSkillPolicy       `json:"auto_skills,omitempty"`
	LSPServers          []string               `json:"lsp_servers,omitempty"`
	CodeMap             bool                   `json:"code_map,omitempty"`
	ApprovalPolicy      string                 `json:"approval_policy,omitempty"`
	Unattended          bool                   `json:"unattended,omitempty"`
	Fork                *ForkReference         `json:"fork,omitempty"`
	Import              *SessionImport         `json:"import,omitempty"`
	Reminder            *ReminderOrigin        `json:"reminder,omitempty"`
	ReadShare           int                    `json:"read_share,omitempty"`
	AllowRouteChange    bool                   `json:"allow_route_change,omitempty"`
	RouteAsked          bool                   `json:"route_asked,omitempty"`
	PlanSwitchOff       bool                   `json:"plan_switch_off,omitempty"`
	EffortIntent        string                 `json:"effort_intent,omitempty"`
	Intent              *intents.Reference     `json:"intent,omitempty"`
	OwnerInput          *OwnerInput            `json:"owner_input,omitempty"`
	Goal                *GoalReference         `json:"goal,omitempty"`
	ReviewReference     *ReviewReference       `json:"review_reference,omitempty"`
	Checks              []GoalCheckCommand     `json:"checks,omitempty"`
	MemoryGate          *RunMemoryGate         `json:"memory_gate,omitempty"`
	EndProcessesWithRun bool                   `json:"end_processes_with_run,omitempty"`
	ToolMask            *ToolMask              `json:"tool_mask,omitempty"`
	ToolsOff            *ToolsOff              `json:"tools_off,omitempty"`
	Once                *OnceInstruction       `json:"once,omitempty"`
}

type OnceInstruction struct {
	Text string `json:"text"`
}

func (o *OnceInstruction) section() string {
	if o == nil {
		return ""
	}
	return "\n\nFor this request only, the person also asked the following. It grants nothing this request does not already allow:\n" + o.Text
}

type ToolsOff struct {
	Groups []string `json:"groups"`
}

func (t *ToolsOff) drops(name string, source registry.Source, effects registry.Effects, opaque bool) bool {
	for _, group := range t.groups() {
		switch {
		case group == protocol.ToolGroupChanges && !onlyReads(name, source, effects, opaque),
			group == protocol.ToolGroupBrowser && source.Kind == registry.Builtin && source.ID == "browser",
			group == protocol.ToolGroupWeb && effects&registry.Outbound != 0,
			group == protocol.ToolGroupOutside && (source.Kind == registry.MCP || source.Kind == registry.Plugin):
			return true
		}
	}
	return false
}

func onlyReads(name string, source registry.Source, effects registry.Effects, opaque bool) bool {
	return effects == registry.Read && !opaque || source.Kind == registry.Builtin &&
		(name == "ask_user" || slices.Contains(runtools.RunRecords, name) ||
			effects == registry.Outbound && slices.Contains(runtools.WebReading, name))
}

func (t *ToolsOff) groups() []string {
	if t == nil {
		return nil
	}
	return t.Groups
}

func hostedAllowed(r Request, name string) bool {
	effects := registry.Write
	if name == "search_web" {
		effects = registry.Outbound
	}
	return r.ToolMask.Allows(name) && !r.ToolsOff.drops(name, registry.Source{Kind: registry.Builtin, ID: "hosted"}, effects, false)
}

type ToolMask struct {
	Tools []string `json:"tools"`
}

func (m *ToolMask) Allows(name string) bool {
	return m == nil || slices.Contains(m.Tools, name)
}

type ReminderOrigin struct {
	ID     string    `json:"id"`
	Due    time.Time `json:"due"`
	Missed int       `json:"missed"`
}

func (r Request) unattended() bool { return r.Unattended || r.AgentClient }
