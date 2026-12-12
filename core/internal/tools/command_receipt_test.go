package tools_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

type receiptRecorder struct {
	started, finished []tools.CommandReceipt
	onStart           func(tools.CommandReceipt)
	startErr          error
	finishErr         error
}

func (r *receiptRecorder) executor(workspace string) tools.Executor {
	return tools.Executor{Workspace: workspace, Policy: tools.Policy{Exec: true},
		CommandStarted: func(receipt tools.CommandReceipt) error {
			r.started = append(r.started, receipt)
			if r.onStart != nil {
				r.onStart(receipt)
			}
			return r.startErr
		},
		CommandFinished: func(receipt tools.CommandReceipt) error {
			r.finished = append(r.finished, receipt)
			return r.finishErr
		}}
}

func commandArguments(t *testing.T, argv []string, timeout int) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(struct {
		Argv    []string `json:"argv"`
		Timeout int      `json:"timeout_seconds"`
	}{argv, timeout})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func runCommand(ctx context.Context, t *testing.T, executor tools.Executor, argv []string) (string, error) {
	t.Helper()
	return tools.BoundWorkspaceForTest(t, executor).Execute(ctx, provider.ToolCall{ID: "call-1", Name: "run_command", Arguments: commandArguments(t, argv, 5)})
}

func onlyReceipt(t *testing.T, receipts []tools.CommandReceipt) tools.CommandReceipt {
	t.Helper()
	if len(receipts) != 1 {
		t.Fatalf("expected one receipt, got %d: %+v", len(receipts), receipts)
	}
	return receipts[0]
}

func TestCommandStartHookRunsAfterValidationAndItsFailurePreventsLaunch(t *testing.T) {
	directory := t.TempDir()
	recorder := &receiptRecorder{}
	denied := recorder.executor(directory)
	denied.Policy.Exec = false
	if _, err := runCommand(t.Context(), t, denied, []string{"/bin/sh", "-c", "true"}); !errors.Is(err, tools.ErrPermission) {
		t.Fatalf("policy denial changed: %v", err)
	}
	if _, err := tools.BoundWorkspaceForTest(t, recorder.executor(directory)).Execute(t.Context(), provider.ToolCall{Name: "run_command",
		Arguments: commandArguments(t, []string{"/bin/sh"}, -1)}); !errors.Is(err, tools.ErrArguments) {
		t.Fatalf("argument validation changed: %v", err)
	}
	if len(recorder.started)+len(recorder.finished) != 0 {
		t.Fatalf("hooks ran before validation: %+v", recorder)
	}

	marker := filepath.Join(directory, "marker")
	refused := errors.New("journal unavailable")
	recorder.startErr = refused
	recorder.onStart = func(tools.CommandReceipt) {
		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("command ran before the start hook: %v", err)
		}
	}
	output, err := runCommand(t.Context(), t, recorder.executor(directory), []string{"/bin/sh", "-c", "printf x > marker"})
	if !errors.Is(err, refused) || output != "" {
		t.Fatalf("start hook failure was not returned: %q %v", output, err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("command launched despite start hook failure: %v", err)
	}
	started := onlyReceipt(t, recorder.started)
	if started.ToolCallID != "call-1" || started.Outcome != tools.CommandOutcomeStarted || started.CWD != directory ||
		started.Executable != "/bin/sh" || started.ExitCode != nil || started.OutputState != tools.CommandOutputUnavailable ||
		started.StartedAt.IsZero() || !started.FinishedAt.IsZero() || started.Output != nil {
		t.Fatalf("unexpected start receipt: %+v", started)
	}
	if len(recorder.finished) != 0 {
		t.Fatalf("finish hook ran without execution: %+v", recorder.finished)
	}
}

func TestCommandReceiptRecordsNonzeroExitAndRawOutput(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "must-not-leak")
	directory := t.TempDir()
	argv := []string{"/bin/sh", "-c", `printf x >> count; printf '\377\376%s' "${OPENAI_API_KEY-unset}"; exit 3`}
	recorder := &receiptRecorder{onStart: func(receipt tools.CommandReceipt) { receipt.Argv[0] = "mutated" }}
	output, err := runCommand(t.Context(), t, recorder.executor(directory), argv)
	if err == nil || !strings.Contains(err.Error(), "command exited with status 3") {
		t.Fatalf("nonzero exit error changed: %v", err)
	}
	var legacy struct {
		ExitCode  int  `json:"exit_code"`
		Truncated bool `json:"truncated"`
	}
	if err := json.Unmarshal([]byte(output), &legacy); err != nil || legacy.ExitCode != 3 || legacy.Truncated {
		t.Fatalf("legacy tool text changed: %q %v", output, err)
	}
	if count, err := os.ReadFile(filepath.Join(directory, "count")); err != nil || string(count) != "x" {
		t.Fatalf("command did not run exactly once: %q %v", count, err)
	}
	started, finished := onlyReceipt(t, recorder.started), onlyReceipt(t, recorder.finished)
	want := []byte("\xff\xfeunset")
	if !slices.Equal(finished.Argv, argv) || finished.ToolCallID != "call-1" || finished.CWD != directory ||
		finished.Executable != "/bin/sh" || finished.Outcome != tools.CommandOutcomeExited ||
		finished.ExitCode == nil || *finished.ExitCode != 3 || !bytes.Equal(finished.Output, want) ||
		finished.OutputState != tools.CommandOutputComplete || finished.DroppedBytes != 0 {
		t.Fatalf("unexpected finish receipt: %+v", finished)
	}
	if !finished.StartedAt.Equal(started.StartedAt) || finished.FinishedAt.Before(finished.StartedAt) {
		t.Fatalf("receipt times are inconsistent: %v %v %v", started.StartedAt, finished.StartedAt, finished.FinishedAt)
	}
	encoded, err := json.Marshal(finished)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["output"] != base64.StdEncoding.EncodeToString(want) || fields["exit_code"] != float64(3) ||
		fields["outcome"] != "exited" || fields["output_state"] != "complete" || fields["tool_call_id"] != "call-1" {
		t.Fatalf("unexpected receipt JSON: %s", encoded)
	}
}

func TestCommandFinishHookErrorAccompaniesSuccess(t *testing.T) {
	refused := errors.New("journal full")
	recorder := &receiptRecorder{finishErr: refused}
	output, err := runCommand(t.Context(), t, recorder.executor(t.TempDir()), []string{"/bin/sh", "-c", "printf ok"})
	if !errors.Is(err, refused) {
		t.Fatalf("finish hook error was not returned: %v", err)
	}
	if output != `{"exit_code":0,"output":"ok","truncated":false}` {
		t.Fatalf("legacy success text changed: %q", output)
	}
	finished := onlyReceipt(t, recorder.finished)
	if finished.Outcome != tools.CommandOutcomeExited || finished.ExitCode == nil || *finished.ExitCode != 0 ||
		string(finished.Output) != "ok" {
		t.Fatalf("unexpected finish receipt: %+v", finished)
	}
}

func TestCommandReceiptCountsDroppedBytes(t *testing.T) {
	recorder := &receiptRecorder{}
	output, err := runCommand(t.Context(), t, recorder.executor(t.TempDir()), []string{"/bin/sh", "-c", "head -c 70000 /dev/zero"})
	if err != nil {
		t.Fatal(err)
	}
	var legacy struct {
		Output    string `json:"output"`
		Truncated bool   `json:"truncated"`
	}
	if err := json.Unmarshal([]byte(output), &legacy); err != nil || !legacy.Truncated || len(legacy.Output) != 64<<10 {
		t.Fatalf("legacy truncation changed: %v %v %d", err, legacy.Truncated, len(legacy.Output))
	}
	finished := onlyReceipt(t, recorder.finished)
	if len(finished.Output) != 64<<10 || finished.OutputState != tools.CommandOutputTruncated ||
		finished.DroppedBytes != 70000-64<<10 || !bytes.Equal(finished.Output, make([]byte, 64<<10)) {
		t.Fatalf("unexpected truncation receipt: len=%d state=%s dropped=%d",
			len(finished.Output), finished.OutputState, finished.DroppedBytes)
	}
}

func TestCommandReceiptReportsLaunchFailure(t *testing.T) {
	refused := errors.New("journal full")
	recorder := &receiptRecorder{finishErr: refused}
	missing := filepath.Join(t.TempDir(), "missing")
	_, err := runCommand(t.Context(), t, recorder.executor(t.TempDir()), []string{missing})
	if err == nil || !strings.Contains(err.Error(), "launch command") || !errors.Is(err, refused) {
		t.Fatalf("launch failure errors were not both returned: %v", err)
	}
	onlyReceipt(t, recorder.started)
	finished := onlyReceipt(t, recorder.finished)
	if finished.Outcome != tools.CommandOutcomeLaunchFailed || finished.ExitCode != nil ||
		finished.OutputState != tools.CommandOutputUnavailable || finished.Output != nil || finished.Executable != missing {
		t.Fatalf("unexpected launch failure receipt: %+v", finished)
	}
}

func TestCommandReceiptReportsSignalTermination(t *testing.T) {
	recorder := &receiptRecorder{}
	_, err := runCommand(t.Context(), t, recorder.executor(t.TempDir()), []string{"/bin/sh", "-c", "printf before; kill -KILL $$"})
	if err == nil || !strings.Contains(err.Error(), "command exited with status -1") {
		t.Fatalf("legacy signal error changed: %v", err)
	}
	finished := onlyReceipt(t, recorder.finished)
	if finished.Outcome != tools.CommandOutcomeInterrupted || finished.ExitCode != nil || string(finished.Output) != "before" {
		t.Fatalf("unexpected signal receipt: %+v", finished)
	}
}

func TestCommandReceiptChild(t *testing.T) {
	socket := os.Getenv("BIV_CORE_RECEIPT_TEST_SOCKET")
	if socket == "" {
		return
	}
	if _, err := os.Stdout.Write([]byte("partial\xff")); err != nil {
		t.Fatal(err)
	}
	connection, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if _, err := connection.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, connection); err != nil {
		t.Fatal(err)
	}
}

func runAfterPartialOutput(ctx context.Context, t *testing.T, executor tools.Executor, interrupt func()) (string, error) {
	t.Helper()
	directory, err := os.MkdirTemp("/tmp", "biv-core-receipt-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	socket := filepath.Join(directory, "ready.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BIV_CORE_RECEIPT_TEST_SOCKET", socket)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		output string
		err    error
	}
	done := make(chan outcome, 1)
	bound := tools.BoundWorkspaceForTest(t, executor)
	go func() {
		output, err := bound.Execute(ctx, provider.ToolCall{ID: "call-1", Name: "run_command",
			Arguments: commandArguments(t, []string{binary, "-test.run=^TestCommandReceiptChild$"}, 10)})
		done <- outcome{output, err}
	}()
	connection, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if err := connection.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(connection, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	interrupt()
	select {
	case result := <-done:
		return result.output, result.err
	case <-time.After(5 * time.Second):
		t.Fatal("command did not stop")
		return "", nil
	}
}

func TestCommandReceiptRetainsPartialOutputOnCancellation(t *testing.T) {
	refused := errors.New("journal full")
	recorder := &receiptRecorder{finishErr: refused}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	output, err := runAfterPartialOutput(ctx, t, recorder.executor(t.TempDir()), cancel)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, refused) || output != "" {
		t.Fatalf("cancellation result changed: %q %v", output, err)
	}
	finished := onlyReceipt(t, recorder.finished)
	if finished.Outcome != tools.CommandOutcomeCancelled || finished.ExitCode != nil ||
		!bytes.Equal(finished.Output, []byte("partial\xff")) || finished.OutputState != tools.CommandOutputComplete {
		t.Fatalf("unexpected cancellation receipt: %+v", finished)
	}
}

type expiringContext struct {
	context.Context
	done chan struct{}
	once sync.Once
}

func (c *expiringContext) Done() <-chan struct{} { return c.done }

func (c *expiringContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (c *expiringContext) expire() { c.once.Do(func() { close(c.done) }) }

func TestCommandReceiptRetainsPartialOutputAtDeadline(t *testing.T) {
	recorder := &receiptRecorder{}
	ctx := &expiringContext{Context: context.Background(), done: make(chan struct{})}
	t.Cleanup(ctx.expire)
	output, err := runAfterPartialOutput(ctx, t, recorder.executor(t.TempDir()), ctx.expire)
	if !errors.Is(err, context.DeadlineExceeded) || output != "" {
		t.Fatalf("deadline result changed: %q %v", output, err)
	}
	finished := onlyReceipt(t, recorder.finished)
	if finished.Outcome != tools.CommandOutcomeTimedOut || finished.ExitCode != nil ||
		!bytes.Equal(finished.Output, []byte("partial\xff")) || finished.OutputState != tools.CommandOutputComplete {
		t.Fatalf("unexpected deadline receipt: %+v", finished)
	}
}
