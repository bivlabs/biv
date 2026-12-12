package protocol

import "strings"

const TurnReceiptMethod = "turn/receipt"

type TurnReceipt struct {
	RunReceipt
	Turn            TurnID              `json:"turn,omitempty"`
	Thread          ThreadID            `json:"thread,omitempty"`
	Cut             uint64              `json:"cut,omitempty"`
	Hold            *ResumeHold         `json:"hold,omitempty"`
	Impact          string              `json:"impact,omitempty"`
	NextChoices     []string            `json:"next_choices,omitempty"`
	Progress        *ReceiptProgress    `json:"progress,omitempty"`
	Assumptions     []ReceiptAssumption `json:"assumptions,omitempty"`
	ToolsNotOffered []string            `json:"tools_not_offered,omitempty"`
	PicturesKept    int                 `json:"pictures_kept,omitempty"`
	Usage           *UsageSplit         `json:"usage,omitempty"`
}

type ReceiptAssumption struct {
	Choice string `json:"choice"`
	Option string `json:"option"`
}

type ReceiptProgress struct {
	Cut            string            `json:"cut" wirevalues:"[\"confirmed\",\"unknown\"]"`
	Sequence       uint64            `json:"sequence,omitempty"`
	CompletedSteps []string          `json:"completed_steps,omitempty"`
	CheckRefs      []ReceiptCheckRef `json:"check_refs,omitempty"`
	Rounds         *int              `json:"rounds_used,omitempty"`
}

type ReceiptCheckRef struct {
	Turn     TurnID `json:"turn"`
	Sequence uint64 `json:"sequence"`
}

func AdmissionReceipt(f *Error, thread ThreadID) (TurnReceipt, bool) {
	var out TurnReceipt
	if f == nil || f.Code != CodeBiv || f.Data == nil {
		return out, false
	}
	if reason, ok := strings.CutPrefix(string(f.Data.Kind), "sign_in_required."); ok {
		switch reason {
		case "absent", "locked", "transient", "unverifiable":
			out.Outcome, out.Reason = RunSignInRequired, reason
		}
	} else if f.Data.Kind == "limit.plan_window_used" {
		out.Outcome, out.Reason = RunLimit, "plan_window_used"
		out.NextChoices = []string{"return_after_reset"}
		out.Progress = &ReceiptProgress{Cut: "unknown"}
	}
	if out.Outcome == "" {
		return out, false
	}
	out.Thread, out.Report, out.Route = thread, f.Data.Message, f.Data.Route
	return out, true
}

func ReceiptExit(o RunOutcome) int {
	switch o {
	case RunDone:
		return 0
	case RunNeedsAnswer:
		return 2
	case RunNeedsOwner:
		return 3
	case RunLimit:
		return 4
	case RunSignInRequired:
		return 5
	case RunEmpty:
		return 6
	case RunDenied:
		return 7
	case RunCancelled:
		return 130
	default:
		return 1
	}
}
