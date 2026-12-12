package protocol

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

const MaxShellResults = 16

type ShellRequest struct {
	RequestID     string  `json:"request_id"`
	Workspace     string  `json:"workspace"`
	Command       string  `json:"command"`
	ExecutionPath *string `json:"execution_path,omitempty"`
}

func (s ShellRequest) Validate() error {
	if err := validateExecutionPath(s.ExecutionPath); err != nil {
		return err
	}
	if err := ValidateID(s.RequestID); err != nil {
		return err
	}
	if strings.TrimSpace(s.Command) == "" || len(s.Command) > 64<<10 || !filepath.IsAbs(s.Workspace) {
		return fmt.Errorf("%w: a shell command needs text and an absolute workspace", ErrInvalid)
	}
	return nil
}

type PastInput struct {
	Text      string    `json:"text"`
	Kind      string    `json:"kind"`
	Time      time.Time `json:"time"`
	Workspace string    `json:"workspace"`
	SessionID string    `json:"session_id"`
	RunID     string    `json:"run_id"`
}

type RecallRequest struct {
	RequestID string `json:"request_id"`
	Workspace string `json:"workspace"`
	SessionID string `json:"session_id"`
}

func (r RecallRequest) Validate() error {
	if err := ValidateID(r.RequestID); err != nil {
		return err
	}
	if err := ValidateID(r.SessionID); err != nil {
		return err
	}
	if !filepath.IsAbs(r.Workspace) {
		return fmt.Errorf("%w: a recall needs an absolute workspace", ErrInvalid)
	}
	return nil
}

type RecalledInput struct {
	Source    string     `json:"source"`
	RequestID string     `json:"request_id"`
	ItemID    string     `json:"item_id,omitempty"`
	Text      string     `json:"text"`
	Images    []ImageRef `json:"images,omitempty"`
	Time      time.Time  `json:"time"`
}

type InputWithdrawal struct {
	RequestID string          `json:"request_id"`
	Stop      bool            `json:"stop"`
	Steers    []RecalledInput `json:"steers"`
	FollowUps []RecalledInput `json:"follow_ups"`
}

type RecallReceipt struct {
	RequestID string          `json:"request_id"`
	RunID     string          `json:"run_id"`
	Stopped   bool            `json:"stopped"`
	Inputs    []RecalledInput `json:"inputs"`
}

type WorkspaceQuitRequest struct {
	RequestID string `json:"request_id"`
	Workspace string `json:"workspace"`
}

func (r WorkspaceQuitRequest) Validate() error {
	if err := ValidateID(r.RequestID); err != nil {
		return err
	}
	if !filepath.IsAbs(r.Workspace) {
		return fmt.Errorf("%w: a workspace quit needs an absolute workspace", ErrInvalid)
	}
	return nil
}

type WorkspaceQuitSession struct {
	SessionID string          `json:"session_id"`
	RunID     string          `json:"run_id"`
	Stopped   bool            `json:"stopped"`
	Inputs    []RecalledInput `json:"inputs"`
}

type WorkspaceQuitReceipt struct {
	RequestID    string                 `json:"request_id"`
	Workspace    string                 `json:"workspace"`
	Sessions     []WorkspaceQuitSession `json:"sessions"`
	PausedQueues []string               `json:"paused_queues"`
	PausedGoals  []string               `json:"paused_goals"`
}
