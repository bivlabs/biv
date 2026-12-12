package core

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/tools"
)

func captureWorkspace(ctx context.Context, dir string, request Request, contents bool) (evidence.Observation, error) {
	return evidence.CaptureStored(ctx, request.Workspace, *request.Evidence, contents, filepath.Join(dir, "evidence-manifests"))
}

func journalDirectory(j *journal) string { return filepath.Dir(filepath.Dir(j.file.Name())) }

type CommandEvidence struct {
	Receipt         tools.CommandReceipt  `json:"receipt"`
	StartedSequence uint64                `json:"started_sequence,omitempty"`
	Before          evidence.Observation  `json:"before"`
	After           *evidence.Observation `json:"after,omitempty"`
}

type WorkspaceOrigin struct {
	RunID    RunID  `json:"run_id"`
	Sequence uint64 `json:"sequence"`
}

func originalBaseline(event Event) *WorkspaceOrigin {
	if event.WorkspaceOrigin != nil {
		copy := *event.WorkspaceOrigin
		return &copy
	}
	return &WorkspaceOrigin{RunID: event.RunID, Sequence: event.Sequence}
}

func evidenceEvent(kind string) bool {
	switch kind {
	case "workspace_baseline", "command_started", "command_finished", "review_created", "acceptance_recorded",
		"file_write_started", "file_write_finished", "file_write_unobserved",
		"approval_requested", "approval_decided", "question_requested", "question_answered",
		"lsp_edit_reviewed", "lsp_edit_started", "lsp_edit_finished", "proposal_recorded", "source_read", "browser_read":
		return true
	}
	return false
}

func (e *Engine) captureBaseline(ctx context.Context, j *journal, run Run) error {
	if run.Request.Evidence == nil {
		return nil
	}
	j.mu.Lock()
	taken := j.index.baseline != 0
	j.mu.Unlock()
	if taken {
		return nil
	}
	e.mu.Lock()
	anchor, err := e.goalEvidenceAnchorLocked(&run.Request)
	e.mu.Unlock()
	if err != nil {
		return err
	}
	if anchor != nil {
		return j.append(Event{Kind: "workspace_baseline", Workspace: anchor.Workspace, WorkspaceOrigin: originalBaseline(*anchor)})
	}
	observation, err := captureWorkspace(ctx, journalDirectory(j), run.Request, true)
	if err != nil {
		return fmt.Errorf("capture workspace baseline: %w", err)
	}
	if !observation.Complete {
		return fmt.Errorf("%w: workspace baseline is incomplete: %v", ErrConflict, observation.Problems)
	}
	return j.append(Event{Kind: "workspace_baseline", Workspace: &observation})
}
