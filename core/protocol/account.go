package protocol

import "time"

type Model struct {
	Provider string   `json:"provider"`
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Efforts  []string `json:"efforts,omitempty"`
}

type ModelSlot struct {
	Name     string `json:"name"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"effort,omitempty"`
}

type ModelListResult struct {
	Models []Model     `json:"models"`
	Slots  []ModelSlot `json:"slots"`
}

type ModelSelectParams struct {
	RequestKey string    `json:"request_key"`
	Slot       ModelSlot `json:"slot"`
}

type QuotaWindow struct {
	Provider         string     `json:"provider"`
	Window           string     `json:"window"`
	UsedPercent      float64    `json:"used_percent"`
	RemainingPercent *float64   `json:"remaining_percent,omitempty"`
	ResetsAt         *time.Time `json:"resets_at,omitempty"`
	Display          Display    `json:"display"`
}

type QuotaResult struct {
	Windows []QuotaWindow `json:"windows"`
}

type QuotaChanged struct {
	Change
	Windows []QuotaWindow `json:"windows"`
}

type UsageReadParams struct {
	Workspace string `json:"workspace,omitempty"`
	Days      int    `json:"days,omitempty"`
}

type UsageReadResult struct {
	ObservedAt        time.Time     `json:"observed_at"`
	Zone              string        `json:"zone"`
	Billing           string        `json:"billing"`
	From              time.Time     `json:"from"`
	To                time.Time     `json:"to"`
	Total             UsageBucket   `json:"total"`
	Days              []UsageBucket `json:"days"`
	Conversations     []UsageBucket `json:"conversations"`
	MoreConversations int           `json:"more_conversations,omitempty"`
}

type UsageBucket struct {
	Day        string      `json:"day,omitempty"`
	Thread     ThreadID    `json:"thread,omitempty"`
	Workspace  string      `json:"workspace,omitempty"`
	Title      string      `json:"title,omitempty"`
	Turns      int         `json:"turns"`
	Measured   int         `json:"measured"`
	Plan       []PlanShare `json:"plan"`
	Tokens     UsageTokens `json:"tokens"`
	Background UsageTokens `json:"background"`
	Elsewhere  bool        `json:"elsewhere,omitempty"`
	Split      *UsageSplit `json:"split,omitempty"`
}

type UsageSplit struct {
	Billing    string      `json:"billing,omitempty"`
	Lead       UsageTokens `json:"lead"`
	Helpers    UsageTokens `json:"helpers"`
	Other      UsageTokens `json:"other"`
	Total      UsageTokens `json:"total"`
	HelperRuns int         `json:"helper_runs"`
}

type UsageTokens struct {
	TotalInput    UsageCounter `json:"total_input"`
	OrdinaryInput UsageCounter `json:"ordinary_input"`
	CacheRead     UsageCounter `json:"cache_read"`
	CacheWrite    UsageCounter `json:"cache_write"`
	Output        UsageCounter `json:"output"`
}

type PlanShare struct {
	Provider             string  `json:"provider"`
	Window               string  `json:"window"`
	EstimatedUsedPercent float64 `json:"estimated_used_percent"`
	Turns                int     `json:"turns"`
}

type UsageCounter struct {
	Value      *int64 `json:"value"`
	Reported   int    `json:"reported"`
	Unreported int    `json:"unreported"`
}

type SignIn string

const (
	SignedIn  SignIn = "signed_in"
	SignedOut SignIn = "signed_out"
	Expired   SignIn = "expired"
)

type AuthState struct {
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	Installed     bool       `json:"installed,omitempty"`
	TermsAccepted bool       `json:"terms_accepted,omitempty"`
	Provider      string     `json:"provider"`
	State         SignIn     `json:"state"`
	Account       string     `json:"account,omitempty"`
	Display       Display    `json:"display"`

	SignInGuide SignInGuide `json:"sign_in_guide,omitzero"`
}

type SignInGuide struct {
	TermsNotice string `json:"terms_notice,omitempty"`
	TermsURL    string `json:"terms_url,omitempty"`
	InstallURL  string `json:"install_url,omitempty"`
}

type AuthStatusResult struct {
	Providers []AuthState `json:"providers"`
}

type AuthLoginParams struct {
	RequestKey  string `json:"request_key"`
	Provider    string `json:"provider"`
	AcceptTerms bool   `json:"accept_terms,omitempty"`
}

type AuthLoginResult struct {
	Login string `json:"login"`
	URL   string `json:"url"`
}

type AuthLogoutParams struct {
	RequestKey string `json:"request_key"`
	Provider   string `json:"provider"`
}

type AuthCancelParams struct {
	RequestKey string `json:"request_key"`
	Login      string `json:"login"`
}

type AuthChanged struct {
	Change
	Auth AuthState `json:"auth"`
}
