package core

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/execenv"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/skills"
	"github.com/bivlabs/biv/core/protocol"
)

func ParseRequest(raw Request) (Request, error) {
	if err := validateLoopRequest(raw, false); err != nil {
		return Request{}, err
	}
	if err := validateWorkDisposition(raw); err != nil {
		return Request{}, err
	}
	raw.WorkDisposition = raw.WorkDisposition.clone()
	if err := parseMemoryControlRequest(&raw); err != nil {
		return Request{}, err
	}
	if err := execenv.Validate(raw.ExecutionPath); err != nil {
		return Request{}, errors.Join(ErrInvalid, err)
	}
	raw.ExecutionPath = execenv.Clone(raw.ExecutionPath)
	if raw.IdentityDefault != "" {
		if err := memory.ValidateIdentity(raw.IdentityDefault); err != nil {
			return Request{}, errors.Join(ErrInvalid, err)
		}
		if raw.AgentClient {
			return Request{}, fmt.Errorf("%w: identity_default requires the owner's client", ErrInvalid)
		}
	}
	if raw.Import != nil {
		return Request{}, fmt.Errorf("%w: only a session import records an import", ErrInvalid)
	}
	if raw.Reminder != nil {
		return Request{}, fmt.Errorf("%w: only the reminder runner marks a reminder turn", ErrInvalid)
	}
	if raw.ReadShare != 0 {
		return Request{}, fmt.Errorf("%w: only helper admission lends research reads", ErrInvalid)
	}
	if err := parseToolMask(&raw); err != nil {
		return Request{}, err
	}
	if raw.Once != nil && !protocol.ValidTurnInstruction(raw.Once.Text) {
		return Request{}, fmt.Errorf("%w: an instruction for one request is 1 to %d characters on one line", ErrInvalid, protocol.MaxTurnInstruction)
	}
	if !validAuthBinding(raw.AuthBindingID) {
		return Request{}, fmt.Errorf("%w: invalid account binding identity", ErrInvalid)
	}
	if raw.ClientID != "" && !safeID.MatchString(raw.ClientID) {
		return Request{}, fmt.Errorf("%w: invalid client identity", ErrInvalid)
	}
	if raw.ReuseReads && raw.SourceRunID == "" {
		return Request{}, fmt.Errorf("%w: read reuse requires an exact source run prefix", ErrInvalid)
	}
	if raw.SourceContext && raw.SourceRunID == "" {
		return Request{}, fmt.Errorf("%w: source context requires an exact source run prefix", ErrInvalid)
	}
	if raw.MemoryQuery != "" && (raw.MemoryScope == "" || len(raw.MemoryQuery) > 4096 ||
		strings.TrimSpace(raw.MemoryQuery) == "" || strings.ContainsRune(raw.MemoryQuery, 0)) {
		return Request{}, fmt.Errorf("%w: memory_query requires a selected scope and at most 4096 bytes", ErrInvalid)
	}
	if err := parseGoalReferences(&raw); err != nil {
		return Request{}, err
	}
	if err := parseMemoryGate(&raw); err != nil {
		return Request{}, err
	}
	if raw.Browser != nil {
		if err := raw.Browser.Validate(); err != nil {
			return Request{}, errors.Join(ErrInvalid, err)
		}
		copy := *raw.Browser
		copy.Modes = append([]string(nil), copy.Modes...)
		raw.Browser = &copy
	}
	if raw.Intent != nil {
		if err := raw.Intent.Validate(); err != nil {
			return Request{}, errors.Join(ErrInvalid, err)
		}
		copy := *raw.Intent
		raw.Intent = &copy
	}
	if err := raw.OwnerInput.validate(raw.Prompt); err != nil {
		return Request{}, err
	}
	raw.OwnerInput = raw.OwnerInput.clone()
	unresolvedSlot := raw.ModelSlot != "" && raw.Model == ""
	switch {
	case raw.ModelSlot != "" && !modelroster.ValidSlotName(raw.ModelSlot):
		return Request{}, fmt.Errorf("%w: invalid model slot name", ErrInvalid)
	case unresolvedSlot && (raw.Provider != "" || raw.Auth != "" || raw.Reasoning != (provider.Reasoning{}) ||
		raw.AuthBindingID != "" || raw.ModelChoice != nil):
		return Request{}, fmt.Errorf("%w: a model slot chooses the route, effort and account", ErrInvalid)
	case raw.ModelSlot != "" && !unresolvedSlot && raw.ModelChoice == nil:
		return Request{}, fmt.Errorf("%w: name a model slot or a route, not both", ErrInvalid)
	case raw.ModelSlot == "" && raw.ModelChoice != nil:
		return Request{}, fmt.Errorf("%w: model_choice is recorded only for a model slot", ErrInvalid)
	case raw.RouteAsked && (!raw.AllowRouteChange || raw.ModelSlot != ""):
		return Request{}, fmt.Errorf("%w: route_asked marks only a route change chosen in words", ErrInvalid)
	case raw.PlanSwitchOff && raw.ModelSlot == "":
		return Request{}, fmt.Errorf("%w: plan_switch_off holds only a model slot's work", ErrInvalid)
	case raw.EffortIntent != "" && (raw.Loop.Version != 1 || raw.EffortIntent == modelroster.EffortDefault || !modelroster.ValidEffort(raw.EffortIntent)):
		return Request{}, fmt.Errorf("%w: effort_intent is a loop turn's effort asked for in words", ErrInvalid)
	}
	if len(raw.TaskModelSlots) > modelroster.MaxSlots || raw.Goal != nil && raw.TaskModelSlots != nil {
		return Request{}, fmt.Errorf("%w: at most %d task model slots, and none on a goal's run", ErrInvalid, modelroster.MaxSlots)
	}
	for name, limit := range raw.TaskModelSlots {
		if !modelroster.ValidSlotName(name) || limit < 0 || limit > 16 {
			return Request{}, fmt.Errorf("%w: task_model_slots maps slot names to a cap of 0 to 16", ErrInvalid)
		}
	}
	raw.TaskModelSlots = maps.Clone(raw.TaskModelSlots)
	if !unresolvedSlot {
		if err := raw.Reasoning.Validate(raw.Provider, raw.MaxTokens); err != nil {
			return Request{}, errors.Join(ErrInvalid, err)
		}
	}
	if err := images.ValidateSelection(raw.Images); err != nil {
		return Request{}, errors.Join(ErrInvalid, err)
	}
	raw.Images = append([]images.Ref(nil), raw.Images...)
	if raw.Fork != nil {
		if raw.SessionID != "" || raw.Fork.Validate() != nil {
			return Request{}, fmt.Errorf("%w: fork needs a source run/event and a new session", ErrInvalid)
		}
		copy := *raw.Fork
		raw.Fork = &copy
	}
	switch raw.ApprovalPolicy {
	case "", "granted", "ask", "guarded":
	case askExceptWorkspaceEdit:
		if raw.Loop.Version != 1 || raw.Unattended {
			return Request{}, fmt.Errorf("%w: named edit policy requires an attended loop", ErrInvalid)
		}
	default:
		return Request{}, fmt.Errorf("%w: approval_policy must be granted, ask or guarded", ErrInvalid)
	}
	if raw.ApprovalPolicy == "ask" && raw.Unattended {
		return Request{}, fmt.Errorf("%w: approval_policy ask waits for a decision on each action, so its work cannot be unattended", ErrInvalid)
	}
	if err := skills.ValidateSelection(raw.Skills); err != nil {
		return Request{}, errors.Join(ErrInvalid, err)
	}
	raw.Skills = append([]skills.Ref(nil), raw.Skills...)
	if err := parseAutoSkills(&raw); err != nil {
		return Request{}, err
	}
	if len(raw.LSPServers) > 8 {
		return Request{}, fmt.Errorf("%w: at most eight language servers", ErrInvalid)
	}
	seenServers := make(map[string]bool)
	for _, id := range raw.LSPServers {
		if !safeID.MatchString(id) || seenServers[id] {
			return Request{}, fmt.Errorf("%w: invalid or duplicate language server ID", ErrInvalid)
		}
		seenServers[id] = true
	}
	raw.LSPServers = append([]string(nil), raw.LSPServers...)
	if !safeID.MatchString(raw.RequestID) ||
		(raw.SessionID != "" && !safeID.MatchString(string(raw.SessionID))) {
		return Request{}, fmt.Errorf("%w: invalid request or session ID", ErrInvalid)
	}
	if (raw.SourceRunID == "") != (raw.SourceSequence == 0) ||
		raw.SourceRunID != "" && !safeID.MatchString(string(raw.SourceRunID)) {
		return Request{}, fmt.Errorf("%w: source run ID and positive event sequence must be supplied together", ErrInvalid)
	}
	if !unresolvedSlot {
		switch raw.Provider {
		case provider.OpenAI, provider.Anthropic:
		default:
			return Request{}, fmt.Errorf("%w: unsupported provider", ErrInvalid)
		}
		switch raw.Auth {
		case provider.APIKey, provider.OAuth:
		default:
			return Request{}, fmt.Errorf("%w: select api-key or oauth", ErrInvalid)
		}
	}
	if !raw.Cache.Valid() {
		return Request{}, fmt.Errorf("%w: cache must be reuse or provider-default", ErrInvalid)
	}
	if raw.ContextBytes != 0 && (raw.ContextBytes < 1024 || raw.ContextBytes > 4<<20) ||
		raw.CompactAtTokens < 0 || raw.CompactAtTokens > 1<<30 ||
		raw.CompactionMaxTokens < 0 || raw.CompactionMaxTokens > 65536 ||
		raw.Compact && raw.SessionID == "" && raw.Fork == nil {
		return Request{}, fmt.Errorf("%w: invalid context limits or compaction without a session", ErrInvalid)
	}
	if raw.Compaction != "" && raw.Compaction != CompactionAuto && raw.Compaction != CompactionOff ||
		raw.CompactionReserve < 0 || raw.CompactionReserve > 1<<30 || raw.CompactionKeep < 0 || raw.CompactionKeep > 1<<30 {
		return Request{}, fmt.Errorf("%w: compaction must be auto or off, with reserve and keep tokens 0..1073741824", ErrInvalid)
	}
	seenShell := make(map[string]bool, len(raw.ShellResults))
	for _, id := range raw.ShellResults {
		if !safeID.MatchString(id) || seenShell[id] || len(raw.ShellResults) > maxShellResults {
			return Request{}, fmt.Errorf("%w: shell results name at most %d distinct process IDs", ErrInvalid, maxShellResults)
		}
		seenShell[id] = true
	}
	if len(raw.ShellResults) == 0 {
		raw.ShellResults = nil
	}
	if !unresolvedSlot && strings.TrimSpace(raw.Model) == "" || strings.TrimSpace(raw.Prompt) == "" && len(raw.Images) == 0 ||
		len(raw.Prompt) > 1<<20 || len(raw.Instructions) > 64<<10 || !filepath.IsAbs(raw.Workspace) {
		return Request{}, fmt.Errorf("%w: model, non-empty text or images, and absolute workspace required", ErrInvalid)
	}
	switch raw.Mode {
	case "plan":
		if raw.AllowWrite || raw.AllowExec && !raw.Investigation || raw.AllowMemoryWrite {
			return Request{}, fmt.Errorf("%w: plan is read-only", ErrInvalid)
		}
	case "work":
	default:
		return Request{}, fmt.Errorf("%w: mode must be plan or work", ErrInvalid)
	}
	if raw.Investigation && (raw.Mode != "plan" || !raw.AllowExec || raw.Goal != nil || raw.ReviewReference != nil) {
		return Request{}, fmt.Errorf("%w: investigation requires ordinary plan with an exec grant and no goal or review reference", ErrInvalid)
	}
	if raw.MaxRetries < 0 || raw.MaxRetries > RunRetriesMax || raw.MaxTurns < 0 || raw.MaxTurns > RunTurnsMax || raw.MaxTokens < 0 ||
		raw.MaxTokens > MaxOutputTokens || raw.Timeout < 0 || raw.Timeout > RunTimeoutMax {
		return Request{}, fmt.Errorf("%w: invalid execution limits", ErrInvalid)
	}
	if raw.MaxTasks < 0 || raw.MaxTasks > 16 || raw.TaskTurns < 0 || raw.TaskTurns > 256 ||
		raw.MaxTasks == 0 && raw.TaskTurns != 0 {
		return Request{}, fmt.Errorf("%w: max_tasks (1..16) enables delegation with task_turns 0..256 (0: no shared turn pool); task_turns needs max_tasks", ErrInvalid)
	}
	switch raw.MemoryScope {
	case "", "user", "workspace", "all":
	default:
		return Request{}, fmt.Errorf("%w: memory_scope must be user, workspace, all or empty", ErrInvalid)
	}
	if raw.AllowMemoryWrite && raw.MemoryScope == "" {
		return Request{}, fmt.Errorf("%w: memory writes require an explicit memory scope", ErrInvalid)
	}
	if requested := raw.MemoryTypes; len(requested) > 0 {
		raw.MemoryTypes = nil
		for _, kind := range memory.Types {
			if slices.Contains(requested, kind) {
				raw.MemoryTypes = append(raw.MemoryTypes, kind)
			}
		}
		if raw.MemoryScope == "" || len(raw.MemoryTypes) != len(requested) {
			return Request{}, fmt.Errorf("%w: memory_types names distinct record types and needs a memory scope", ErrInvalid)
		}
	}
	if raw.ContextWindowTokens < 0 || raw.ContextWindowTokens > 1<<30 ||
		raw.ContextMarginTokens < 0 || raw.ContextMarginTokens > 1<<30 ||
		raw.ContextWindowTokens == 0 && raw.ContextMarginTokens != 0 && !raw.ModelLimits ||
		raw.ContextWindowTokens > 0 && raw.ContextWindowTokens <= int64(raw.MaxTokens)+raw.ContextMarginTokens {
		return Request{}, fmt.Errorf("%w: context window must exceed output limit plus margin", ErrInvalid)
	}
	raw.Workspace = filepath.Clean(raw.Workspace)
	if raw.Evidence != nil {
		scope, err := evidence.Normalize(*raw.Evidence)
		if err != nil {
			return Request{}, fmt.Errorf("%w: evidence scope: %v", ErrInvalid, err)
		}
		raw.Evidence = &scope
	}
	return raw, nil
}

func validateLoopRequest(r Request, child bool) error {
	if r.Loop == (LoopRequest{}) {
		if r.RefreshExtTools {
			return fmt.Errorf("%w: refreshing outside tools requires a loop run", ErrInvalid)
		}
		return nil
	}
	if err := r.Loop.Validate(); err != nil {
		return errors.Join(ErrInvalid, err)
	}
	if child || r.Mode != "work" || r.Goal != nil || r.ReviewReference != nil ||
		r.MemoryExtraction != nil || r.MemoryGate != nil || len(r.Checks) != 0 ||
		r.Import != nil || r.SourceRunID != "" || r.SourceSequence != 0 {
		return fmt.Errorf("%w: loop applies only to ordinary top-level work outside a goal", ErrInvalid)
	}
	return nil
}
