package protocol

import "time"

type ProcessID string

type WorkState string

const (
	WorkRunning   WorkState = "running"
	WorkWaiting   WorkState = "waiting"
	WorkCompleted WorkState = "completed"
	WorkStopped   WorkState = "stopped"
	WorkFailed    WorkState = "failed"
)

type Process struct {
	ID        ProcessID  `json:"id"`
	Workspace string     `json:"workspace"`
	Thread    ThreadID   `json:"thread,omitempty"`
	Command   string     `json:"command"`
	State     WorkState  `json:"state"`
	ExitCode  *int       `json:"exit_code,omitempty"`
	Display   Display    `json:"display"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

type ProcessListResult struct {
	Processes []Process `json:"processes"`
}

type ProcessCleanupParams struct {
	RequestKey string `json:"request_key"`
	Workspace  string `json:"workspace"`
}

const ProcessFitMethod = "process/fit"

type ProcessFitParams struct {
	Thread ThreadID `json:"thread"`
	Cols   int      `json:"cols"`
	Rows   int      `json:"rows"`
}
