package server

import (
	"errors"
	"net/http"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/diagnostics"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/execenv"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/policy"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/skills"
)

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	code := ""
	var affected *int
	var planLimit *core.PlanLimitWait
	var limit *service.LimitError
	var launchError *execenv.LaunchError
	var recoveryError *core.GoalRecoveryError
	var releaseError *core.RecoveryReleaseError
	var slotRefusal *core.TaskSlotRefusal
	var unavailable *core.SlotUnavailableError
	var slotUnavailable *core.SlotUnavailable
	var blockedBy []core.RecoveryDependent
	var release *core.RecoveryRelease
	var workError *core.WorkDispositionError
	var applicabilityError *core.MemoryApplicabilityError
	var termsNotice, termsURL, installURL string
	switch {
	case errors.As(err, &applicabilityError):
		code = applicabilityError.Code
		switch code {
		case "memory_applicability_invalid":
			status = http.StatusBadRequest
		case "memory_applicability_forbidden":
			status = http.StatusForbidden
		case "memory_applicability_not_found", "memory_applicability_session_not_found":
			status = http.StatusNotFound
		case "memory_applicability_unavailable", "memory_applicability_write_unconfirmed":
			status = http.StatusServiceUnavailable
		default:
			status = http.StatusConflict
		}
	case errors.Is(err, core.ErrWorkSourcePermission):
		status = http.StatusForbidden
	case errors.As(err, &workError):
		code = workError.Code
		switch code {
		case "work_disposition_invalid", "work_resume_invalid", "work_pending_cursor_invalid":
			status = http.StatusBadRequest
		case "work_pending_not_found":
			status = http.StatusNotFound
		case "work_pending_unavailable":
			status = http.StatusServiceUnavailable
		default:
			status = http.StatusConflict
		}
	case errors.Is(err, core.ErrGoalRecoveryPermission):
		status = http.StatusForbidden
	case errors.As(err, &recoveryError):
		status, code = http.StatusConflict, recoveryError.Code
	case errors.As(err, &releaseError):
		status, code = http.StatusConflict, releaseError.Code
		switch code {
		case "not_found":
			status = http.StatusNotFound
		case "recovery_operator_only":
			status = http.StatusForbidden
		}
		blockedBy, release = releaseError.BlockedBy, releaseError.Release
	case errors.Is(err, core.ErrMemoryControlPermission):
		status = http.StatusForbidden
	case errors.Is(err, core.ErrMemoryLearningDisabled):
		status, code = http.StatusConflict, "memory_learning_disabled"
	case errors.Is(err, core.ErrMemorySourceIneligible):
		status, code = http.StatusConflict, "memory_source_ineligible"
	case errors.As(err, &launchError):
		status = http.StatusUnprocessableEntity
	case errors.As(err, &limit):
		status, code = http.StatusTooManyRequests, limit.Code
	case errors.Is(err, core.ErrQuarantined), errors.Is(err, processes.ErrQuarantined):
		status, code = http.StatusServiceUnavailable, "journal_quarantined"
	case errors.As(err, &unavailable):
		status, code, slotUnavailable = http.StatusConflict, "slot_unavailable", unavailable.Unavailable()
	case errors.As(err, &slotRefusal) && slotRefusal.Code != "plan_limit_stop":
		status, code = http.StatusConflict, slotRefusal.Code
	case errors.Is(err, core.ErrPlanLimitStop):
		status, code = http.StatusConflict, "plan_limit_stop"
		var stop *core.PlanLimitStopError
		if errors.As(err, &stop) {
			planLimit = stop.Wait()
		}
	case errors.Is(err, access.ErrInUse):
		status, code = http.StatusConflict, "auth_in_use"
		var use *access.InUseError
		if errors.As(err, &use) {
			count := use.Count
			affected = &count
		}
	case errors.Is(err, access.ErrRevisionConflict):
		status, code = http.StatusConflict, "revision_conflict"
	case errors.Is(err, access.ErrRequestConflict):
		status, code = http.StatusConflict, "request_conflict"
	case errors.Is(err, access.ErrBindingMismatch):
		status, code = http.StatusConflict, "binding_mismatch"
	case errors.Is(err, errOwnLogin):
		status, code = http.StatusConflict, "own_login_route"
	case errors.Is(err, provider.ErrClaudeCodeRouteOff):
		status, code = http.StatusConflict, "claude_code_route_off"
	case errors.Is(err, claudecode.ErrTermsNotAccepted):
		status, code = http.StatusBadRequest, "claude_code_terms_required"
		termsNotice, termsURL = claudecode.TermsNotice, claudecode.TermsURL
	case errors.Is(err, claudecode.ErrNotInstalled):
		status, code = http.StatusConflict, "claude_code_not_installed"
		installURL = claudecode.InstallURL
	case errors.Is(err, access.ErrRecoveryRequired):
		status, code = http.StatusServiceUnavailable, "recovery_required"
	case errors.Is(err, access.ErrClosed), errors.Is(err, access.ErrUnsafeStore),
		errors.Is(err, access.ErrStoreInUse), errors.Is(err, access.ErrStateFull):
		status, code = http.StatusServiceUnavailable, "auth_unavailable"
	case errors.Is(err, provider.ErrCredentials), errors.Is(err, provider.ErrAuthentication):
		status, code = http.StatusUnauthorized, "auth_required"
	case errors.Is(err, modelroster.ErrSubscriptionOnly):
		status, code = http.StatusBadRequest, "subscription_route_required"
	case errors.Is(err, provider.ErrInvalidInput):
		status = http.StatusBadRequest
	case errors.Is(err, control.ErrUnauthorized), errors.Is(err, control.ErrExpired), errors.Is(err, control.ErrRevoked):
		status = http.StatusUnauthorized
	case errors.Is(err, control.ErrForbidden):
		status = http.StatusForbidden
	case errors.Is(err, control.ErrInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, control.ErrConflict):
		status = http.StatusConflict
	case errors.Is(err, control.ErrClosed), errors.Is(err, control.ErrCorrupt):
		status = http.StatusServiceUnavailable
	case errors.Is(err, policy.ErrInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, policy.ErrChanged):
		status = http.StatusConflict
	case errors.Is(err, core.ErrWorkspaceTooBroad):
		status, code = http.StatusConflict, "workspace_too_broad"
	case errors.Is(err, core.ErrGoalNotFound):
		status = http.StatusNotFound
	case errors.Is(err, core.ErrGoalBudget):
		status = http.StatusConflict
	case errors.Is(err, intents.ErrInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, intents.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, intents.ErrConflict):
		status = http.StatusConflict
	case errors.Is(err, intents.ErrClosed):
		status = http.StatusServiceUnavailable
	case errors.Is(err, lsp.ErrInvalid), errors.Is(err, lsp.ErrUnsupported):
		status = http.StatusBadRequest
	case errors.Is(err, lsp.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, lsp.ErrConflict):
		status = http.StatusConflict
	case errors.Is(err, lsp.ErrLimit):
		status = http.StatusTooManyRequests
	case errors.Is(err, lsp.ErrClosed), errors.Is(err, lsp.ErrUnavailable):
		status = http.StatusServiceUnavailable
	case errors.Is(err, core.ErrInvalid), errors.Is(err, processes.ErrInvalid), errors.Is(err, memory.ErrInvalid), errors.Is(err, drafts.ErrInvalid), errors.Is(err, skills.ErrInvalid), errors.Is(err, images.ErrInvalid),
		errors.Is(err, modelroster.ErrInvalid), errors.Is(err, modelroster.ErrInvalidDefault),
		errors.Is(err, modelroster.ErrInvalidSlots):
		status = http.StatusBadRequest
	case errors.Is(err, core.ErrNotFound), errors.Is(err, processes.ErrNotFound), errors.Is(err, memory.ErrNotFound), errors.Is(err, skills.ErrNotFound), errors.Is(err, images.ErrNotFound),
		errors.Is(err, diagnostics.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, core.ErrConflict), errors.Is(err, processes.ErrConflict), errors.Is(err, memory.ErrConflict), errors.Is(err, drafts.ErrConflict), errors.Is(err, skills.ErrConflict), errors.Is(err, images.ErrCorrupt):
		status = http.StatusConflict
	case errors.Is(err, core.ErrClosed), errors.Is(err, processes.ErrClosed), errors.Is(err, memory.ErrClosed),
		errors.Is(err, modelroster.ErrConfiguration):
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, struct {
		Error           string                   `json:"error"`
		Code            string                   `json:"code,omitempty"`
		Affected        *int                     `json:"affected_active_work_count,omitempty"`
		PlanLimit       *core.PlanLimitWait      `json:"plan_limit,omitempty"`
		Terms           string                   `json:"terms_notice,omitempty"`
		TermsURL        string                   `json:"terms_url,omitempty"`
		Install         string                   `json:"install_url,omitempty"`
		LaunchError     *execenv.LaunchError     `json:"launch_error,omitempty"`
		BlockedBy       []core.RecoveryDependent `json:"blocked_by,omitempty"`
		Release         *core.RecoveryRelease    `json:"release,omitempty"`
		SlotUnavailable *core.SlotUnavailable    `json:"slot_unavailable,omitempty"`
	}{err.Error(), code, affected, planLimit, termsNotice, termsURL, installURL, launchError, blockedBy, release, slotUnavailable})
}
