package policy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

const (
	MaxInputBytes      = 4 << 20
	MaxOutputBytes     = 2 << 20
	MaxErrorBytes      = 32 << 10
	Timeout            = 20 * time.Second
	CapabilityFDEnv    = "BIV_CORE_POLICY_CAPABILITY_FD"
	MaxCapabilityBytes = 256
)

var ErrOutputLimit = errors.New("policy command output limit exceeded")

type Result struct {
	Policy     Selection `json:"policy"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	Outcome    string    `json:"outcome"`
	ExitCode   *int      `json:"exit_code,omitempty"`
	Output     []byte    `json:"output"`
	Stderr     []byte    `json:"stderr,omitempty"`
	Truncated  bool      `json:"truncated"`
}

func (r *Registry) Invoke(parent context.Context, selection Selection, input []byte) (result Result, err error) {
	return r.invoke(parent, selection, input, "", nil)
}

func (r *Registry) InvokeWithCapability(parent context.Context, selection Selection, input []byte, token string, raceExitDelay *time.Duration) (Result, error) {
	if len(token) == 0 || len(token) > MaxCapabilityBytes || raceExitDelay != nil && *raceExitDelay < 0 {
		return Result{Policy: selection, Outcome: "not_started", FinishedAt: time.Now().UTC()}, ErrInvalid
	}
	for _, c := range []byte(token) {
		if c < 33 || c > 126 {
			return Result{Policy: selection, Outcome: "not_started", FinishedAt: time.Now().UTC()}, ErrInvalid
		}
	}
	return r.invoke(parent, selection, input, token, raceExitDelay)
}

func (r *Registry) invoke(parent context.Context, selection Selection, input []byte, token string, raceExitDelay *time.Duration) (result Result, err error) {
	selection.Args = append([]string(nil), selection.Args...)
	result.Policy = selection
	result.Outcome = "not_started"
	defer func() { result.FinishedAt = time.Now().UTC() }()
	if err := parent.Err(); err != nil {
		return result, err
	}
	if selection.Validate() != nil || len(input) > MaxInputBytes {
		return result, ErrInvalid
	}
	if _, err := r.Get(selection.SHA256); err != nil {
		return result, err
	}
	work, err := os.MkdirTemp("", "biv-core-policy-")
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	deadline, stop := context.WithTimeout(parent, Timeout)
	defer stop()
	ctx, cancel := context.WithCancelCause(deadline)
	defer cancel(nil)
	output := &boundedOutput{limit: MaxOutputBytes, overflow: func() { cancel(ErrOutputLimit) }}
	stderr := &boundedOutput{limit: MaxErrorBytes, overflow: func() { cancel(ErrOutputLimit) }}
	cmd := exec.CommandContext(ctx, filepath.Join(r.directory, selection.SHA256), selection.Args...)
	cmd.Dir = work
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + work, "TMPDIR=" + work, "LANG=C"}
	if raceExitDelay != nil {
		cmd.Env = append(cmd.Env, fmt.Sprintf("GORACE=atexit_sleep_ms=%d", raceExitDelay.Milliseconds()))
	}
	if token != "" {
		reader, writer, pipeErr := os.Pipe()
		if pipeErr != nil {
			return result, errors.New("create private policy capability channel")
		}
		defer reader.Close()
		_, writeErr := writer.WriteString(token)
		closeErr := writer.Close()
		if writeErr != nil || closeErr != nil {
			return result, errors.New("write private policy capability channel")
		}
		cmd.ExtraFiles = []*os.File{reader}
		cmd.Env = append(cmd.Env, CapabilityFDEnv+"=3")
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(input), output, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	result.StartedAt = time.Now().UTC()
	runErr := cmd.Run()
	result.Output, result.Truncated = output.snapshot()
	var errorTruncated bool
	result.Stderr, errorTruncated = stderr.snapshot()
	result.Truncated = result.Truncated || errorTruncated
	if token != "" && (bytes.Contains(result.Output, []byte(token)) || bytes.Contains(result.Stderr, []byte(token))) {
		result.Output, result.Stderr = nil, nil
		result.Outcome = "failed"
		return result, errors.New("policy command exposed its private capability")
	}
	if cmd.ProcessState != nil && cmd.ProcessState.Exited() {
		code := cmd.ProcessState.ExitCode()
		result.ExitCode = &code
	}
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, ErrOutputLimit):
		result.Outcome = "output_limit"
		return result, ErrOutputLimit
	case errors.Is(cause, context.DeadlineExceeded):
		result.Outcome = "timed_out"
		return result, cause
	case cause != nil:
		result.Outcome = "cancelled"
		return result, cause
	case cmd.Process == nil:
		result.Outcome = "launch_failed"
		return result, runErr
	case runErr != nil:
		result.Outcome = "failed"
		return result, fmt.Errorf("policy command failed: %w", runErr)
	default:
		result.Outcome = "exited"
		return result, nil
	}
}

type boundedOutput struct {
	mu        sync.Mutex
	data      []byte
	limit     int
	truncated bool
	overflow  func()
}

func (w *boundedOutput) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := min(len(data), w.limit-len(w.data))
	w.data = append(w.data, data[:n]...)
	if n != len(data) {
		w.truncated = true
		w.overflow()
		return n, ErrOutputLimit
	}
	return n, nil
}

func (w *boundedOutput) snapshot() ([]byte, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]byte(nil), w.data...), w.truncated
}
