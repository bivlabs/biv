package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/bivlabs/biv/core/internal/sessions"
)

const WorkspaceEntryLimit = 1024

type WorkspaceInspection struct {
	Workspace           string            `json:"workspace"`
	Kind                string            `json:"kind"`
	Entries             int               `json:"entries"`
	Files               int               `json:"files"`
	Directories         int               `json:"directories"`
	Other               int               `json:"other"`
	Complete            bool              `json:"complete"`
	Limit               int               `json:"limit"`
	CapturedAt          time.Time         `json:"captured_at"`
	Instructions        string            `json:"instructions,omitempty"`
	InstructionFiles    []InstructionFile `json:"instruction_files,omitempty"`
	InstructionsProblem string            `json:"instructions_problem,omitempty"`
}

func (e *Engine) InspectWorkspace(ctx context.Context, workspace string) (_ WorkspaceInspection, err error) {
	if !sessions.ValidLabelWorkspace(workspace) {
		return WorkspaceInspection{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return WorkspaceInspection{}, err
	}
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return WorkspaceInspection{}, ErrClosed
	}
	return inspectWorkspace(ctx, workspace)
}

func inspectWorkspace(ctx context.Context, workspace string) (_ WorkspaceInspection, err error) {
	directory, err := os.Open(workspace)
	if errors.Is(err, os.ErrNotExist) {
		return WorkspaceInspection{}, fmt.Errorf("%w: workspace does not exist", ErrNotFound)
	}
	if err != nil {
		return WorkspaceInspection{}, fmt.Errorf("open workspace for inspection: %w", err)
	}
	defer func() { err = errors.Join(err, directory.Close()) }()
	info, err := directory.Stat()
	if err != nil {
		return WorkspaceInspection{}, err
	}
	if !info.IsDir() {
		return WorkspaceInspection{}, fmt.Errorf("%w: workspace is not a directory", ErrInvalid)
	}
	entries, err := directory.ReadDir(WorkspaceEntryLimit + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return WorkspaceInspection{}, fmt.Errorf("inspect workspace entries: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return WorkspaceInspection{}, err
	}
	result := WorkspaceInspection{Workspace: workspace, Kind: "empty", Complete: len(entries) <= WorkspaceEntryLimit,
		Limit: WorkspaceEntryLimit, CapturedAt: time.Now().UTC()}
	if len(entries) > WorkspaceEntryLimit {
		entries = entries[:WorkspaceEntryLimit]
	}
	result.Entries = len(entries)
	if len(entries) > 0 {
		result.Kind = "existing"
	}
	for _, entry := range entries {
		switch {
		case entry.IsDir():
			result.Directories++
		case entry.Type().IsRegular():
			result.Files++
		default:
			result.Other++
		}
	}
	sections, err := workspaceInstructions(workspace, false)
	if err != nil {
		return WorkspaceInspection{}, fmt.Errorf("open workspace for inspection: %w", err)
	}
	for _, section := range sections {
		result.InstructionFiles = append(result.InstructionFiles, section.file)
		if section.file.Status != "skipped" && result.Instructions == "" {
			result.Instructions = section.file.Path
		}
	}
	return result, nil
}
