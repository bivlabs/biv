package protocol

import "time"

type PreviewOpenParams struct {
	Item ItemID `json:"item"`
}

type Computer struct {
	Available bool         `json:"available"`
	Active    bool         `json:"active"`
	Paused    bool         `json:"paused"`
	Display   Display      `json:"display"`
	App       *ComputerApp `json:"app,omitempty"`
	Wanted    ThreadID     `json:"wanted,omitempty"`
}

type ComputerApp struct {
	Name     string `json:"name"`
	BundleID string `json:"bundle_id"`
}

type ComputerResult struct {
	Computer Computer `json:"computer"`
}

type ComputerPauseParams struct {
	RequestKey string `json:"request_key"`
	Paused     bool   `json:"paused"`
}

type ComputerChanged struct {
	Change
	Computer Computer `json:"computer"`
}

type DiagnosticsParams struct {
	Day string `json:"day,omitempty"`
}

type Failure struct {
	ID       string    `json:"id"`
	Time     time.Time `json:"time"`
	Provider string    `json:"provider,omitempty"`
	Display  Display   `json:"display"`
}

type DiagnosticsResult struct {
	Failures []Failure `json:"failures"`
}

type QuarantinedJournal struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type RecoveryResult struct {
	Journals []QuarantinedJournal `json:"journals"`
}
