package protocol

type Decision string

const (
	DecisionApprove Decision = "approve"
	DecisionDeny    Decision = "deny"
	DecisionExpired Decision = "expired"
)

type Effect string

const (
	EffectOutbound     Effect = "outbound"
	EffectIrreversible Effect = "irreversible"
	EffectUnknown      Effect = "unknown"
)

type Approval struct {
	ID       string    `json:"id"`
	Turn     TurnID    `json:"turn"`
	Item     ItemID    `json:"item"`
	Revision uint64    `json:"revision"`
	SHA256   string    `json:"sha256"`
	Effect   Effect    `json:"effect"`
	Display  Display   `json:"display"`
	Decision *Decision `json:"decision,omitempty"`
}

type ApprovalDecideParams struct {
	RequestKey string   `json:"request_key"`
	ID         string   `json:"id"`
	Revision   uint64   `json:"revision"`
	SHA256     string   `json:"sha256"`
	Decision   Decision `json:"decision"`
}

type ApprovalResult struct {
	Approval Approval `json:"approval"`
}

type ApprovalChanged struct {
	Change
	Approval Approval `json:"approval"`
}

type Choice struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

const BriefConfirmChoice = "yes"

type Answer struct {
	Choices []string `json:"choices,omitempty"`
	Text    string   `json:"text,omitempty"`
	Given   bool     `json:"given,omitempty"`
}

const PrivateServiceKey = "service_key"

type PrivateAsk struct {
	For   string `json:"for" wirevalues:"[\"service_key\"]"`
	Where string `json:"where"`
}

type Question struct {
	ID        string      `json:"id"`
	Turn      TurnID      `json:"turn"`
	Revision  uint64      `json:"revision"`
	Display   Display     `json:"display"`
	Choices   []Choice    `json:"choices,omitempty"`
	Multiple  bool        `json:"multiple,omitempty"`
	AllowText bool        `json:"allow_text,omitempty"`
	Answer    *Answer     `json:"answer,omitempty"`
	SHA256    string      `json:"sha256,omitempty"`
	Expired   bool        `json:"expired,omitempty"`
	Interview int         `json:"interview,omitempty"`
	Required  bool        `json:"required,omitempty"`
	Private   *PrivateAsk `json:"private,omitempty"`
}

type QuestionAnswerParams struct {
	RequestKey  string      `json:"request_key"`
	ID          string      `json:"id"`
	Revision    uint64      `json:"revision"`
	Answer      Answer      `json:"answer"`
	SHA256      string      `json:"sha256,omitempty"`
	InputSource InputSource `json:"input_source,omitempty" wirevalues:"[\"typed\",\"pasted\"]"`
	Private     string      `json:"private,omitempty"`
}

type QuestionResult struct {
	Question Question `json:"question"`
}

type QuestionChanged struct {
	Change
	Question Question `json:"question"`
}
