package protocol

import "time"

const TurnResumeMethod = "turn/resume"

type ResumeMode string

const (
	ResumeObserve  ResumeMode = "observe"
	ResumeContinue ResumeMode = "continue"
)

type TurnResumeParams struct {
	Turn       TurnID     `json:"turn"`
	Mode       ResumeMode `json:"mode" wirevalues:"[\"observe\",\"continue\"]"`
	RequestKey string     `json:"request_key,omitempty"`
}

type ResumeHold struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Revision    uint64    `json:"revision"`
	SHA256      string    `json:"sha256"`
	Deadline    time.Time `json:"deadline"`
	Disposition string    `json:"disposition"`
}

type ResumeReceipt struct {
	RunReceipt
	StoppedTurns     []TurnID    `json:"stopped_turns,omitempty"`
	StoppedProcesses []ProcessID `json:"stopped_processes,omitempty"`
}

type TurnResumeResult struct {
	Turn    TurnID         `json:"turn"`
	Thread  ThreadID       `json:"thread"`
	Cut     uint64         `json:"cut"`
	State   string         `json:"state"`
	Hold    *ResumeHold    `json:"hold,omitempty"`
	Receipt *ResumeReceipt `json:"receipt,omitempty"`
	Replay  bool           `json:"replay"`
}
