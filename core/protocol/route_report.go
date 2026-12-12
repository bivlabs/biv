package protocol

import "time"

type RouteReport struct {
	Asked   string     `json:"asked"`
	Ran     string     `json:"ran,omitempty"`
	Model   string     `json:"model,omitempty"`
	Why     string     `json:"why" wirevalues:"[\"retried\",\"plan_low\",\"plan_stopped\",\"signed_out\",\"both_stopped\"]"`
	Retries int        `json:"retries,omitempty"`
	ResetAt *time.Time `json:"reset_at,omitempty"`
	Choices []string   `json:"choices,omitempty"`
}
