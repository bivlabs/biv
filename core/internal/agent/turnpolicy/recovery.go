package turnpolicy

const MaxRetries = 1

const Restarted = "core_restarted"

type Impact string
type NextChoice string

const (
	Retrying  Impact = "retrying_same_route"
	Stopped   Impact = "generation_stopped"
	Partial   Impact = "partial_output"
	Uncertain Impact = "effect_unknown"

	RetryLater NextChoice = "retry_same_route_later"
	Inspect    NextChoice = "inspect_progress"
	AfterReset NextChoice = "return_after_reset"
	SignIn     NextChoice = "check_sign_in"
	Revise     NextChoice = "revise_request"
	Continue   NextChoice = "continue_remaining_checklist"
	StartNew   NextChoice = "start_new_turn"
)

func Recovery(action, reason string, transient, output, uncertain, open bool) (Impact, []NextChoice) {
	switch {
	case uncertain:
		return Uncertain, []NextChoice{Inspect}
	case output:
		return Partial, []NextChoice{Inspect}
	case action != "stop":
		return Retrying, nil
	case reason == Restarted && open:
		return Stopped, []NextChoice{Continue}
	case reason == Restarted:
		return Stopped, []NextChoice{StartNew}
	case reason == "plan_window_used":
		return Stopped, []NextChoice{AfterReset}
	case reason == "auth_expired" || reason == "auth_revoked":
		return Stopped, []NextChoice{SignIn}
	case transient:
		return Stopped, []NextChoice{RetryLater}
	case reason == "bad_request" || reason == "context_overflow":
		return Stopped, []NextChoice{Revise}
	default:
		return Stopped, []NextChoice{Inspect}
	}
}
