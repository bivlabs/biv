package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/execenv"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
)

type ShellRequest struct {
	RequestID     string  `json:"request_id"`
	Workspace     string  `json:"workspace"`
	Command       string  `json:"command"`
	ExecutionPath *string `json:"execution_path,omitempty"`
}

const shellOwner = "shell"

const (
	shellResultLines = 2000
	shellResultBytes = 50 << 10
	maxShellResults  = 16
)

var terminalControl = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)

func (e *Engine) StartShell(ctx context.Context, input ShellRequest) (processes.Record, error) {
	if err := execenv.Validate(input.ExecutionPath); err != nil {
		return processes.Record{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if !safeID.MatchString(input.RequestID) || strings.TrimSpace(input.Command) == "" ||
		len(input.Command) > 64<<10 || !filepath.IsAbs(input.Workspace) {
		return processes.Record{}, fmt.Errorf("%w: a shell command needs an ID, text and an absolute workspace", ErrInvalid)
	}
	workspace := filepath.Clean(input.Workspace)
	e.mu.Lock()
	err := e.checkWorkspaceAvailableLocked(workspace)
	if e.closed {
		err = ErrClosed
	}
	e.mu.Unlock()
	if err != nil {
		return processes.Record{}, err
	}
	record, err := e.Processes.Start(ctx, processes.Owner{RunID: shellOwner, Workspace: workspace,
		ExecutionPath: input.ExecutionPath},
		processes.Start{RequestID: input.RequestID, Argv: []string{userShell(), "-c", input.Command}})
	if err != nil {
		return processes.Record{}, err
	}
	if _, err := e.Processes.Write(ctx, record.ID, processes.Input{RequestID: "stdin-eof", EOF: true}); err != nil &&
		!errors.Is(err, processes.ErrConflict) {
		return record, err
	}
	return record, nil
}

func userShell() string {
	if shell := os.Getenv("SHELL"); filepath.IsAbs(shell) {
		if info, err := os.Stat(shell); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return shell
		}
	}
	return "/bin/sh"
}

func (e *Engine) checkShellResults(request Request) error {
	for _, id := range request.ShellResults {
		record, _, err := e.Processes.Status(id)
		if err != nil {
			return fmt.Errorf("%w: shell result %s: %v", ErrInvalid, id, err)
		}
		if record.Owner.RunID != shellOwner || record.Owner.Workspace != filepath.Clean(request.Workspace) {
			return fmt.Errorf("%w: %s is not a command the owner ran in this workspace", ErrInvalid, id)
		}
		if record.State == processes.Running {
			return fmt.Errorf("%w: shell command %s is still running", ErrConflict, id)
		}
	}
	return nil
}

func (e *Engine) shellResults(j *journal, request Request) ([]provider.Message, error) {
	var messages []provider.Message
	for _, id := range request.ShellResults {
		view, _, err := e.Processes.Snapshot(id, 0)
		if err != nil {
			return nil, err
		}
		message := provider.Message{Role: provider.User, Content: shellResultText(view)}
		record := view.Process
		if err := j.append(Event{Kind: "shell_result", Message: &message, Process: &record}); err != nil {
			return nil, err
		}
		messages = append(messages, message)
	}
	return messages, nil
}

func shellResultText(view processes.View) string {
	record := view.Process
	command := strings.Join(record.Request.Argv, " ")
	if len(record.Request.Argv) == 3 && record.Request.Argv[1] == "-c" {
		command = record.Request.Argv[2]
	}
	var output []byte
	for _, event := range view.Events {
		if event.Kind == "output" {
			output = append(output, event.Data...)
		}
	}
	text := terminalControl.ReplaceAllString(strings.ToValidUTF8(string(output), "\uFFFD"), "")
	text = strings.TrimRight(strings.ReplaceAll(text, "\r", ""), "\n")
	text, cut := outputTail(text, shellResultLines, shellResultBytes)
	var b strings.Builder
	fmt.Fprintf(&b, "Ran `%s`\n", command)
	if text == "" {
		b.WriteString("(no output)")
	} else {
		fmt.Fprintf(&b, "```\n%s\n```", text)
	}
	switch {
	case record.State == processes.Cancelled:
		b.WriteString("\n\n(command cancelled)")
	case record.State == processes.Interrupted:
		b.WriteString("\n\n(command interrupted: the core stopped while it ran)")
	case record.ExitCode != nil && *record.ExitCode != 0:
		fmt.Fprintf(&b, "\n\nCommand exited with code %d", *record.ExitCode)
	case record.ExitCode == nil && record.Error != "":
		fmt.Fprintf(&b, "\n\nCommand failed: %s", record.Error)
	}
	switch {
	case record.DroppedBytes > 0:
		fmt.Fprintf(&b, "\n\n[Output truncated: %d bytes after the first 1 MiB were not kept, so this is not its end]", record.DroppedBytes)
	case cut:
		fmt.Fprintf(&b, "\n\n[Output truncated to its last %d lines or %d KiB]", shellResultLines, shellResultBytes>>10)
	}
	return b.String()
}

func outputTail(text string, maxLines, maxBytes int) (string, bool) {
	cut := false
	if strings.Count(text, "\n") >= maxLines {
		start := len(text)
		for range maxLines {
			start = strings.LastIndexByte(text[:start], '\n')
		}
		text, cut = text[start+1:], true
	}
	if len(text) > maxBytes {
		text, cut = text[len(text)-maxBytes:], true
		if i := strings.IndexByte(text, '\n'); i >= 0 && i+1 < len(text) {
			text = text[i+1:]
		} else {
			for len(text) > 0 && !utf8.RuneStart(text[0]) {
				text = text[1:]
			}
		}
	}
	return text, cut
}
