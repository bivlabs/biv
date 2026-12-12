package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bivlabs/biv/core/internal/execenv"
)

const (
	CommandOutcomeStarted      = "started"
	CommandOutcomeExited       = "exited"
	CommandOutcomeLaunchFailed = "launch_failed"
	CommandOutcomeCancelled    = "cancelled"
	CommandOutcomeTimedOut     = "timed_out"
	CommandOutcomeInterrupted  = "interrupted"

	CommandOutputComplete    = "complete"
	CommandOutputTruncated   = "truncated"
	CommandOutputUnavailable = "unavailable"
)

const (
	DefaultCommandTimeout = 1800
	MaxCommandTimeout     = 86400
)

type CommandReceipt struct {
	ToolCallID   string                `json:"tool_call_id"`
	Argv         []string              `json:"argv"`
	CWD          string                `json:"cwd"`
	Executable   string                `json:"executable,omitempty"`
	Interpreter  string                `json:"interpreter,omitempty"`
	StartedAt    time.Time             `json:"started_at"`
	FinishedAt   time.Time             `json:"finished_at,omitzero"`
	Outcome      string                `json:"outcome"`
	ExitCode     *int                  `json:"exit_code"`
	Output       []byte                `json:"output"`
	DroppedBytes int64                 `json:"dropped_bytes"`
	OutputState  string                `json:"output_state"`
	OutputRef    *CommandOutputRef     `json:"output_ref,omitempty"`
	CaptureState string                `json:"capture_state,omitempty"`
	Outside      *CommandTargetReceipt `json:"outside,omitempty"`
}

func (r CommandReceipt) clone() CommandReceipt {
	r.Argv = slices.Clone(r.Argv)
	r.Output = bytes.Clone(r.Output)
	if r.Outside != nil {
		out := *r.Outside
		out.Targets = slices.Clone(out.Targets)
		r.Outside = &out
	}
	if r.OutputRef != nil {
		ref := *r.OutputRef
		r.OutputRef = &ref
	}
	if r.ExitCode != nil {
		code := *r.ExitCode
		r.ExitCode = &code
	}
	return r
}

type boundedOutput struct {
	mu        sync.Mutex
	buffer    bytes.Buffer
	truncated bool
	dropped   int64
	tail      []byte
}

func (b *boundedOutput) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := max(0, (64<<10)-b.buffer.Len())
	if len(data) >= 4096 {
		b.tail = append(b.tail[:0], data[len(data)-4096:]...)
	} else {
		b.tail = append(b.tail, data...)
		if len(b.tail) > 4096 {
			b.tail = append(b.tail[:0], b.tail[len(b.tail)-4096:]...)
		}
	}
	if len(data) > remaining {
		b.truncated = true
		b.dropped += int64(len(data) - remaining)
	}
	_, err := b.buffer.Write(data[:min(len(data), remaining)])
	return len(data), err
}

func (b *boundedOutput) snapshot() ([]byte, bool, int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.buffer.Bytes()), b.truncated, b.dropped
}

func (b *boundedOutput) previewWithTail() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	total := int64(b.buffer.Len()) + b.dropped
	tailStart := total - int64(len(b.tail))
	prefix := max(0, (64<<10)-len(b.tail)-160)
	marker := fmt.Sprintf("\n[preview gap: bytes %d..%d of %d; final bytes %d..%d below]\n",
		prefix, tailStart, total, tailStart, total)
	out := append([]byte(nil), b.buffer.Bytes()[:prefix]...)
	out = append(out, marker...)
	return append(out, b.tail...)
}

type commandArguments = struct {
	Argv    []string `json:"argv"`
	Timeout int      `json:"timeout_seconds"`
}

func (e Executor) command(ctx context.Context, callID string, data []byte) (string, error) {
	var args commandArguments
	if err := decode(data, &args); err != nil {
		return "", err
	}
	if args.Timeout == 0 {
		args.Timeout = DefaultCommandTimeout
	}
	if len(args.Argv) == 0 || args.Argv[0] == "" || args.Timeout < 1 || args.Timeout > MaxCommandTimeout {
		return "", ErrArguments
	}
	if err := e.blocked(args.Argv); err != nil {
		return "", err
	}
	commandCtx, cancel := context.WithTimeout(ctx, time.Duration(args.Timeout)*time.Second)
	defer cancel()
	path := execenv.Snapshot(e.ExecutionPath)
	if err := execenv.Validate(path); err != nil {
		return "", errors.Join(ErrArguments, err)
	}
	resolved := execenv.Resolve(e.Workspace, *path, args.Argv[0])
	var cmd *exec.Cmd
	if resolved.Status == execenv.Found {
		cmd = exec.CommandContext(commandCtx, resolved.Executable, args.Argv[1:]...)
		cmd.Args[0] = args.Argv[0]
		cmd.Dir = e.Workspace
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error {
			err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			if errors.Is(err, syscall.ESRCH) {
				return os.ErrProcessDone
			}
			return err
		}
		cmd.WaitDelay = 2 * time.Second
		unbuffered := false
		for _, variable := range cmd.Environ() {
			name, _, _ := strings.Cut(variable, "=")
			switch name {
			case "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "BIV_CORE_CHROMIUM":
				continue
			case "PYTHONUNBUFFERED":
				unbuffered = true
			}
			cmd.Env = append(cmd.Env, variable)
		}
		cmd.Env = append(cmd.Env, "PATH="+resolved.SearchPath)
		if !unbuffered {
			cmd.Env = append(cmd.Env, "PYTHONUNBUFFERED=1")
		}
		if e.Chromium != "" {
			cmd.Env = append(cmd.Env, "BIV_CORE_CHROMIUM="+e.Chromium)
		}
	}
	var output boundedOutput
	var writer io.Writer = &output
	var live *liveOutput
	if e.CommandOutput != nil {
		live = newLiveOutput(callID, e.CommandOutput, e.OutputInterval)
		writer = io.MultiWriter(&output, live)
	}
	receipt := CommandReceipt{ToolCallID: callID, Argv: slices.Clone(args.Argv), CWD: e.Workspace,
		Outcome: CommandOutcomeStarted, OutputState: CommandOutputUnavailable}
	if cmd != nil {
		receipt.Executable = cmd.Path
	} else if filepath.IsAbs(args.Argv[0]) {
		receipt.Executable = args.Argv[0]
	}
	receipt.Interpreter = commandInterpreter(resolved, args.Argv[0])
	receipt.StartedAt = time.Now().UTC()
	if e.CommandStarted != nil {
		if err := e.CommandStarted(receipt.clone()); err != nil {
			return "", fmt.Errorf("record command start: %w", err)
		}
	}
	var capture CommandCapture
	var drain *commandDrain
	if e.NewCommandCapture != nil {
		capture = e.NewCommandCapture(callID)
		drain = &commandDrain{Writer: io.MultiWriter(writer, capture)}
		writer = drain
	}
	runErr := resolved.Err()
	if cmd != nil {
		cmd.Stdout, cmd.Stderr = writer, writer
		runErr = cmd.Run()
		if runErr != nil && cmd.Process == nil && commandCtx.Err() == nil {
			runErr = resolved.LaunchFailure(runErr)
		}
	}
	ctxErr := commandCtx.Err()
	retained, truncated, dropped := output.snapshot()
	receipt = finishReceipt(receipt, cmd, ctxErr, runErr, retained, truncated, dropped)
	if cmd != nil && cmd.Process != nil {
		receipt.Outside = observedCommandTargets(ctx)
	}
	var captureErr error
	if capture != nil && cmd != nil && cmd.Process != nil {
		receipt.OutputRef, receipt.CaptureState, captureErr = capture.Finish(
			drain.eof && receipt.Outcome == CommandOutcomeExited)
	}
	preview := receipt
	if truncated && capture != nil && capture.PreviewTailNeeded() {
		preview.Output = output.previewWithTail()
	}
	text, err := commandResult(ctxErr, runErr, preview)
	err = errors.Join(err, captureErr)
	if live != nil {
		if liveErr := live.stop(); liveErr != nil {
			err = errors.Join(err, fmt.Errorf("record command output: %w", liveErr))
		}
	}
	if e.CommandFinished != nil {
		if hookErr := e.CommandFinished(receipt.clone()); hookErr != nil {
			err = errors.Join(err, fmt.Errorf("record command finish: %w", hookErr))
		}
	}
	return text, err
}
