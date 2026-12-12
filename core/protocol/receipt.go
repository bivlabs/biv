package protocol

type RunOutcome string

const (
	RunDone           RunOutcome = "done"
	RunFailed         RunOutcome = "failed"
	RunNeedsAnswer    RunOutcome = "needs_answer"
	RunNeedsOwner     RunOutcome = "needs_owner"
	RunDenied         RunOutcome = "denied"
	RunLimit          RunOutcome = "limit"
	RunSignInRequired RunOutcome = "sign_in_required"
	RunEmpty          RunOutcome = "empty"
	RunCancelled      RunOutcome = "cancelled"
)

type RunReceipt struct {
	Outcome       RunOutcome        `json:"outcome" wirevalues:"[\"done\",\"failed\",\"needs_answer\",\"needs_owner\",\"denied\",\"limit\",\"sign_in_required\",\"empty\",\"cancelled\"]"`
	Reason        string            `json:"reason,omitempty"`
	Report        string            `json:"report,omitempty"`
	Changes       []string          `json:"changes,omitempty"`
	Checks        []ReceiptCheck    `json:"checks,omitempty"`
	OpenQuestions []ReceiptQuestion `json:"open_questions,omitempty"`
	PlanUse       []PlanUsage       `json:"plan_use,omitempty"`
	Route         *RouteReport      `json:"route,omitempty"`
}

type CheckStatus string

const (
	CheckPassed    CheckStatus = "passed"
	CheckFailed    CheckStatus = "failed"
	CheckUnchecked CheckStatus = "unchecked"
)

type ReceiptCheck struct {
	Name   string      `json:"name"`
	Status CheckStatus `json:"status" wirevalues:"[\"passed\",\"failed\",\"unchecked\"]"`
}

type ReceiptQuestion struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}
