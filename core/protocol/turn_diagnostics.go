package protocol

import "time"

const TurnDiagnosticsMethod = "turn/diagnostics"

type TurnDiagnosticsParams struct {
	Turn TurnID `json:"turn"`
}

type TurnDiagnostics struct {
	Turn       TurnID              `json:"turn"`
	Thread     ThreadID            `json:"thread"`
	State      string              `json:"state"`
	Error      string              `json:"error,omitempty"`
	Failure    *DiagnosticsFailure `json:"failure,omitempty"`
	Log        []DiagnosticsLine   `json:"log"`
	LogDropped int                 `json:"log_dropped"`
	Bodies     []DiagnosticsBody   `json:"bodies"`
	Input      DiagnosticsInput    `json:"input"`
	Masked     ExportMasked        `json:"masked"`
}

type DiagnosticsFailure struct {
	Category      string `json:"category"`
	Reason        string `json:"reason,omitempty"`
	FailureReason string `json:"failure_reason,omitempty"`
	FailureAction string `json:"failure_action,omitempty"`
	Outcome       string `json:"outcome,omitempty"`
	HTTPStatus    int    `json:"http_status,omitempty"`
}

type DiagnosticsLine struct {
	Sequence uint64    `json:"sequence"`
	Time     time.Time `json:"time"`
	Kind     string    `json:"kind"`
	Detail   string    `json:"detail,omitempty"`
}

type DiagnosticsBody struct {
	ID            string    `json:"id"`
	Time          time.Time `json:"time"`
	FailureReason string    `json:"failure_reason"`
	HTTPStatus    int       `json:"http_status,omitempty"`
	ProviderCode  string    `json:"provider_code,omitempty"`
	Body          string    `json:"body"`
	BodyBytes     int       `json:"body_bytes"`
	Truncated     bool      `json:"truncated,omitempty"`
}

type DiagnosticsInput struct {
	PromptBytes       int   `json:"prompt_bytes"`
	ContextBytes      int   `json:"context_bytes"`
	LimitBytes        int   `json:"limit_bytes"`
	EstimatedTokens   int64 `json:"estimated_tokens"`
	InputBudgetTokens int64 `json:"input_budget_tokens"`
	WindowTokens      int64 `json:"window_tokens"`
	LastInputTokens   int64 `json:"last_input_tokens"`
}
