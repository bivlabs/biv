package protocol

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	ErrInvalid  = errors.New("invalid run request")
	ErrProtocol = errors.New("invalid Biv Core response")
	safeID      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)
)

type Request struct {
	RequestID           string                 `json:"request_id"`
	SessionID           string                 `json:"session_id,omitempty"`
	Provider            string                 `json:"provider"`
	Auth                string                 `json:"auth"`
	Model               string                 `json:"model"`
	Prompt              string                 `json:"prompt"`
	OwnerInput          *OwnerInput            `json:"owner_input,omitempty"`
	IdentityDefault     string                 `json:"identity_default,omitempty"`
	Images              []ImageRef             `json:"images,omitempty"`
	ShellResults        []string               `json:"shell_results,omitempty"`
	ModelSlot           string                 `json:"model_slot,omitempty"`
	ModelChoice         *ModelChoice           `json:"model_choice,omitempty"`
	TaskModelSlots      map[string]int         `json:"task_model_slots,omitempty"`
	Research            bool                   `json:"research,omitempty"`
	Browser             *BrowserPolicy         `json:"browser,omitempty"`
	ObserveWorkspace    bool                   `json:"observe_workspace,omitempty"`
	ReuseReads          bool                   `json:"reuse_reads,omitempty"`
	SourceContext       bool                   `json:"source_context,omitempty"`
	Instructions        string                 `json:"instructions,omitempty"`
	Workspace           string                 `json:"workspace"`
	ExecutionPath       *string                `json:"execution_path,omitempty"`
	Mode                string                 `json:"mode"`
	Investigation       bool                   `json:"investigation,omitempty"`
	AllowWrite          bool                   `json:"allow_write"`
	AllowExec           bool                   `json:"allow_exec"`
	MaxTurns            int                    `json:"max_turns"`
	MaxTokens           int                    `json:"max_tokens"`
	Reasoning           Reasoning              `json:"reasoning,omitzero"`
	Timeout             int                    `json:"timeout_seconds"`
	Cache               string                 `json:"cache,omitempty"`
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
	MemoryQuery         string                 `json:"memory_query,omitempty"`
	AllowMemoryWrite    bool                   `json:"allow_memory_write,omitempty"`
	MemoryGate          *RunMemoryGate         `json:"memory_gate,omitempty"`
	SourceRunID         string                 `json:"source_run_id,omitempty"`
	SourceSequence      uint64                 `json:"source_sequence,omitempty"`
	Evidence            *EvidenceScope         `json:"evidence,omitempty"`
	Skills              []SkillRef             `json:"skills,omitempty"`
	AutoSkills          *AutoSkillPolicy       `json:"auto_skills,omitempty"`
	LSPServers          []string               `json:"lsp_servers,omitempty"`
	CodeMap             bool                   `json:"code_map,omitempty"`
	ApprovalPolicy      string                 `json:"approval_policy,omitempty"`
	Unattended          bool                   `json:"unattended,omitempty"`
	EndProcessesWithRun bool                   `json:"end_processes_with_run,omitempty"`
	Fork                *ForkReference         `json:"fork,omitempty"`
	AllowRouteChange    bool                   `json:"allow_route_change,omitempty"`
	Intent              *IntentReference       `json:"intent,omitempty"`
	Goal                *GoalReference         `json:"goal,omitempty"`
	ReviewReference     *ReviewReference       `json:"review_reference,omitempty"`
	WorkDisposition     WorkDispositionRequest `json:"work_disposition,omitzero"`
	Import              *SessionImport         `json:"import,omitempty"`
	Checks              []GoalCheckCommand     `json:"checks,omitempty"`

	MemoryMode       MemoryMode        `json:"memory_mode,omitempty"`
	MemoryExtraction *MemoryExtraction `json:"memory_extraction,omitempty"`
}

func ValidateID(id string) error {
	if !safeID.MatchString(id) {
		return fmt.Errorf("%w: invalid ID %q", ErrInvalid, id)
	}
	return nil
}

func (r Request) Validate() error {
	if r.Import != nil {
		return fmt.Errorf("%w: an import root cannot be submitted", ErrInvalid)
	}
	if r.WorkDisposition != (WorkDispositionRequest{}) && (!r.OrdinaryWork() || !r.WorkDisposition.valid() || r.Fork != nil && r.WorkDisposition.Resume != nil) {
		return fmt.Errorf("%w: invalid work disposition request or resume", ErrInvalid)
	}
	if err := r.validateMemoryControls(); err != nil {
		return err
	}
	if err := validateExecutionPath(r.ExecutionPath); err != nil {
		return err
	}
	if err := validIdentityText(r.IdentityDefault); err != nil {
		return err
	}
	if r.ReuseReads && r.SourceRunID == "" {
		return fmt.Errorf("%w: read reuse requires an exact source run prefix", ErrInvalid)
	}
	if r.SourceContext && r.SourceRunID == "" {
		return fmt.Errorf("%w: source context requires an exact source run prefix", ErrInvalid)
	}
	if r.MemoryQuery != "" && (r.MemoryScope == "" || len(r.MemoryQuery) > 4096 ||
		strings.TrimSpace(r.MemoryQuery) == "" || strings.ContainsRune(r.MemoryQuery, 0)) {
		return fmt.Errorf("%w: memory_query requires a selected scope and at most 4096 bytes", ErrInvalid)
	}
	if err := r.MemoryGate.validate(r.MemoryScope); err != nil {
		return err
	}
	if r.Browser != nil {
		if err := r.Browser.Validate(); err != nil {
			return err
		}
		for _, mode := range r.Browser.Modes {
			if mode == "profile" {
				return errors.Join(ErrInvalid, ErrBrowserProfileExcluded)
			}
		}
	}
	if r.Intent != nil {
		if err := r.Intent.Validate(); err != nil {
			return err
		}
	}
	if err := r.OwnerInput.Validate(r.Prompt); err != nil {
		return err
	}
	unresolvedSlot := r.ModelSlot != "" && r.Model == ""
	switch {
	case r.ModelSlot != "" && !modelSlotName.MatchString(r.ModelSlot):
		return fmt.Errorf("%w: invalid model slot name", ErrInvalid)
	case unresolvedSlot && (r.Provider != "" || r.Auth != "" || r.Reasoning != (Reasoning{}) || r.ModelChoice != nil):
		return fmt.Errorf("%w: --model-slot chooses the route and effort; leave --provider, --auth, --model and --effort out", ErrInvalid)
	case r.ModelSlot != "" && !unresolvedSlot && r.ModelChoice == nil:
		return fmt.Errorf("%w: name a model slot or a route, not both", ErrInvalid)
	case r.ModelSlot == "" && r.ModelChoice != nil:
		return fmt.Errorf("%w: model_choice is recorded only for a model slot", ErrInvalid)
	}
	if !unresolvedSlot {
		if err := r.Reasoning.Validate(r.Provider, r.MaxTokens); err != nil {
			return err
		}
	}
	if err := ValidateImages(r.Images); err != nil {
		return err
	}
	if r.Fork != nil {
		if err := r.Fork.Validate(); err != nil {
			return err
		}
		if r.SessionID != "" {
			return fmt.Errorf("%w: fork starts a new session, not an existing --session", ErrInvalid)
		}
	}
	switch r.ApprovalPolicy {
	case "", "granted", "ask", "guarded":
	default:
		return fmt.Errorf("%w: approval policy must be granted, ask or guarded", ErrInvalid)
	}
	if r.Unattended && r.ApprovalPolicy == "ask" {
		return fmt.Errorf("%w: a run nobody attends cannot ask for each action", ErrInvalid)
	}
	if len(r.LSPServers) > 8 {
		return fmt.Errorf("%w: at most eight language servers may be connected", ErrInvalid)
	}
	seenServers := make(map[string]bool)
	for _, id := range r.LSPServers {
		if ValidateID(id) != nil || seenServers[id] {
			return fmt.Errorf("%w: invalid or duplicate language server ID", ErrInvalid)
		}
		seenServers[id] = true
	}
	if len(r.Skills) > MaxSkills {
		return fmt.Errorf("%w: at most eight skills may be selected", ErrInvalid)
	}
	seen := make(map[string]bool)
	for _, ref := range r.Skills {
		if err := ref.Validate(); err != nil {
			return err
		}
		key := ref.Scope + "/" + ref.ID
		if seen[key] {
			return fmt.Errorf("%w: duplicate selected skill", ErrInvalid)
		}
		seen[key] = true
	}
	if r.AutoSkills != nil {
		if err := r.AutoSkills.Validate(r.Skills); err != nil {
			return err
		}
	}
	if err := ValidateID(r.RequestID); err != nil {
		return err
	}
	if r.SessionID != "" {
		if err := ValidateID(r.SessionID); err != nil {
			return err
		}
	}
	if (r.SourceRunID == "") != (r.SourceSequence == 0) ||
		r.SourceRunID != "" && !safeID.MatchString(r.SourceRunID) {
		return fmt.Errorf("%w: source run ID and positive event sequence must be supplied together", ErrInvalid)
	}
	if !unresolvedSlot {
		switch r.Provider {
		case "openai", "anthropic":
		default:
			return fmt.Errorf("%w: --provider must be openai or anthropic", ErrInvalid)
		}
		switch r.Auth {
		case "api-key", "oauth":
		default:
			return fmt.Errorf("%w: --auth must be api-key or oauth", ErrInvalid)
		}
	}
	if !unresolvedSlot && strings.TrimSpace(r.Model) == "" || strings.TrimSpace(r.Prompt) == "" && len(r.Images) == 0 {
		return fmt.Errorf("%w: explicit --model and a prompt or image required", ErrInvalid)
	}
	if len(r.Prompt) > 1<<20 || len(r.Instructions) > 64<<10 {
		return fmt.Errorf("%w: prompt exceeds 1 MiB or instructions exceed 64 KiB", ErrInvalid)
	}
	if !filepath.IsAbs(r.Workspace) {
		return fmt.Errorf("%w: absolute workspace required", ErrInvalid)
	}
	switch r.Mode {
	case "plan":
		if r.AllowWrite || r.AllowMemoryWrite || r.AllowExec && !r.Investigation {
			return fmt.Errorf("%w: plan forbids file and memory writes; commands require investigation", ErrInvalid)
		}
	case "work":
	default:
		return fmt.Errorf("%w: mode must be work or plan", ErrInvalid)
	}
	if r.Investigation && (r.Mode != "plan" || !r.AllowExec || r.Goal != nil || r.ReviewReference != nil || r.MemoryGate != nil) {
		return fmt.Errorf("%w: investigation requires ordinary Plan with command authority", ErrInvalid)
	}
	if r.MaxTurns < 0 || r.MaxTurns > MaxRunTurns || r.MaxTokens < 0 ||
		r.MaxTokens > MaxOutputTokens || r.Timeout < 0 || r.Timeout > MaxRunTimeoutSeconds {
		return fmt.Errorf("%w: max-turns 0..1000 (0: no round limit), timeout 0..86400 (0: the engine default of 21600 s), max-tokens 0..1048576 (0 uses the model maximum)", ErrInvalid)
	}
	switch r.Cache {
	case "", "reuse", "provider-default":
	default:
		return fmt.Errorf("%w: cache must be reuse or provider-default", ErrInvalid)
	}
	if r.ContextBytes != 0 && (r.ContextBytes < 1024 || r.ContextBytes > 4<<20) ||
		r.CompactAtTokens < 0 || r.CompactAtTokens > 1<<30 ||
		r.CompactionMaxTokens < 0 || r.CompactionMaxTokens > 65536 ||
		r.Compact && r.SessionID == "" && r.Fork == nil {
		return fmt.Errorf("%w: invalid context limits or compaction without a session", ErrInvalid)
	}
	if r.Compaction != "" && r.Compaction != CompactionAuto && r.Compaction != CompactionOff ||
		r.CompactionReserve < 0 || r.CompactionReserve > 1<<30 || r.CompactionKeep < 0 || r.CompactionKeep > 1<<30 {
		return fmt.Errorf("%w: compaction must be auto or off, with reserve and keep tokens 0..1073741824", ErrInvalid)
	}
	seenShell := make(map[string]bool, len(r.ShellResults))
	for _, id := range r.ShellResults {
		if !safeID.MatchString(id) || seenShell[id] || len(r.ShellResults) > MaxShellResults {
			return fmt.Errorf("%w: shell results name at most %d distinct process IDs", ErrInvalid, MaxShellResults)
		}
		seenShell[id] = true
	}
	if r.ContextWindowTokens < 0 || r.ContextWindowTokens > 1<<30 ||
		r.ContextMarginTokens < 0 || r.ContextMarginTokens > 1<<30 ||
		r.ContextWindowTokens == 0 && r.ContextMarginTokens != 0 && !r.ModelLimits ||
		r.ContextWindowTokens > 0 && r.ContextWindowTokens <= int64(r.MaxTokens)+r.ContextMarginTokens {
		return fmt.Errorf("%w: context window must exceed output limit plus margin", ErrInvalid)
	}
	if r.MaxRetries < 0 || r.MaxRetries > MaxRunRetries {
		return fmt.Errorf("%w: retries must be 0..5", ErrInvalid)
	}
	if r.MaxTasks < 0 || r.MaxTasks > 16 || r.TaskTurns < 0 || r.TaskTurns > 256 ||
		r.MaxTasks == 0 && r.TaskTurns != 0 {
		return fmt.Errorf("%w: max-tasks (1..16) enables delegation with task-turns 0..256 (0: no shared pool); task-turns needs max-tasks", ErrInvalid)
	}
	if len(r.TaskModelSlots) > MaxModelSlots {
		return fmt.Errorf("%w: at most %d task model slots", ErrInvalid, MaxModelSlots)
	}
	for name, limit := range r.TaskModelSlots {
		if !modelSlotName.MatchString(name) || limit < 0 || limit > 16 {
			return fmt.Errorf("%w: task_model_slots maps slot names to a cap of 0 to 16", ErrInvalid)
		}
	}
	switch r.MemoryScope {
	case "", "user", "workspace", "all":
	default:
		return fmt.Errorf("%w: memory must be user, workspace or all", ErrInvalid)
	}
	if r.AllowMemoryWrite && r.MemoryScope == "" {
		return fmt.Errorf("%w: memory writes require an explicit memory scope", ErrInvalid)
	}
	if r.Evidence != nil {
		return r.Evidence.Validate()
	}
	return nil
}
