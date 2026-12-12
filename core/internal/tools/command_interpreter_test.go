package tools_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/tools"
)

func TestCommandReceiptWithoutInterpreterKeepsHeadBytes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	code := 0
	receipt := tools.CommandReceipt{ToolCallID: "c1", Argv: []string{"/bin/echo", "hi"}, CWD: "/w", Executable: "/bin/echo",
		StartedAt: time.Unix(1000, 0).UTC(), FinishedAt: time.Unix(1001, 0).UTC(), Outcome: tools.CommandOutcomeExited,
		ExitCode: &code, Output: []byte("hi\n"), OutputState: tools.CommandOutputComplete}
	data, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	const head = `{"tool_call_id":"c1","argv":["/bin/echo","hi"],"cwd":"/w","executable":"/bin/echo","started_at":"1970-01-01T00:16:40Z",` +
		`"finished_at":"1970-01-01T00:16:41Z","outcome":"exited","exit_code":0,"output":"aGkK","dropped_bytes":0,"output_state":"complete"}`
	if string(data) != head {
		t.Fatalf("receipt bytes changed:\n%s\nwant\n%s", data, head)
	}
	var old tools.CommandReceipt
	if err := json.Unmarshal([]byte(head), &old); err != nil {
		t.Fatal(err)
	}
	if again, err := json.Marshal(old); err != nil || string(again) != head {
		t.Fatalf("old receipt read back as %s (%v)", again, err)
	}
}

func interpreterExecutor(t *testing.T, recorder *receiptRecorder, binDir string) (tools.Executor, string) {
	t.Helper()
	workspace := t.TempDir()
	executor := recorder.executor(workspace)
	executor.ExecutionPath = &binDir
	return executor, workspace
}

func TestCommandInterpreterTwoStagesShareAFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	binDir := t.TempDir()
	fake := filepath.Join(binDir, "python3.12")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexec /bin/sh \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("python3.12", filepath.Join(binDir, "python3")); err != nil {
		t.Fatal(err)
	}
	recorder := &receiptRecorder{}
	executor, workspace := interpreterExecutor(t, recorder, binDir)
	stages := map[string]string{
		"stage1.py": "printf 'month,total\\n01,30\\n02,45\\n' > totals.csv\n",
		"stage2.py": "while IFS=, read -r m v; do printf '%s;%s\\n' \"$m\" \"$v\"; done < totals.csv > chart.csv\n",
	}
	for name, script := range stages {
		if err := os.WriteFile(filepath.Join(workspace, name), []byte(script), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, argv := range [][]string{{"python3", "stage1.py"}, {"python3", "stage2.py"}, {"/bin/echo", "done"}} {
		if _, err := runCommand(t.Context(), t, executor, argv); err != nil {
			t.Fatalf("%v: %v", argv, err)
		}
	}
	chart, err := os.ReadFile(filepath.Join(workspace, "chart.csv"))
	if err != nil || string(chart) != "month;total\n01;30\n02;45\n" {
		t.Fatalf("stage 2 did not read stage 1's file: %q (%v)", chart, err)
	}
	if len(recorder.finished) != 3 {
		t.Fatalf("receipts: %+v", recorder.finished)
	}
	for _, receipt := range recorder.finished[:2] {
		if receipt.Interpreter != "python3.12" || receipt.Outcome != tools.CommandOutcomeExited {
			t.Errorf("stage receipt: interpreter %q, outcome %q", receipt.Interpreter, receipt.Outcome)
		}
	}
	echo := recorder.finished[2]
	data, err := json.Marshal(echo)
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		t.Fatal(err)
	}
	if _, ok := keys["interpreter"]; ok || echo.Interpreter != "" {
		t.Errorf("a command that is no interpreter carries one: %s", data)
	}
}

func TestCommandInterpreterNotFoundIsNamedAndNotExecutableIsNot(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	empty := t.TempDir()
	recorder := &receiptRecorder{}
	executor, _ := interpreterExecutor(t, recorder, empty)
	_, _ = runCommand(t.Context(), t, executor, []string{"python3", "stage1.py"})
	missing := onlyReceipt(t, recorder.finished)
	if missing.Outcome != tools.CommandOutcomeLaunchFailed || missing.Executable != "" || missing.Interpreter != "python3" {
		t.Errorf("not found: outcome %q, executable %q, interpreter %q", missing.Outcome, missing.Executable, missing.Interpreter)
	}
	locked := t.TempDir()
	if err := os.WriteFile(filepath.Join(locked, "python3"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	recorder = &receiptRecorder{}
	executor, _ = interpreterExecutor(t, recorder, locked)
	_, _ = runCommand(t.Context(), t, executor, []string{"python3", "stage1.py"})
	if blocked := onlyReceipt(t, recorder.finished); blocked.Outcome != tools.CommandOutcomeLaunchFailed || blocked.Interpreter != "" {
		t.Errorf("not executable: outcome %q, interpreter %q", blocked.Outcome, blocked.Interpreter)
	}
}
