package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestCommandReportsRealExitAndWritesInWorkspace(t *testing.T) {
	directory := t.TempDir()
	executor := tools.Executor{Workspace: directory, Policy: tools.Policy{Exec: true}}
	output, err := tools.BoundWorkspaceForTest(t, executor).Execute(t.Context(), provider.ToolCall{Name: "run_command",
		Arguments: json.RawMessage(`{"argv":["/bin/sh","-c","printf done > result; printf failed >&2; exit 7"],"timeout_seconds":5}`)})
	if err == nil {
		t.Fatal("nonzero exit was presented as success")
	}
	var result struct {
		ExitCode int    `json:"exit_code"`
		Output   string `json:"output"`
	}
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatal(err)
	}
	data, readErr := os.ReadFile(filepath.Join(directory, "result"))
	if readErr != nil || string(data) != "done" || result.ExitCode != 7 || result.Output != "failed" {
		t.Fatalf("real command outcome lost: %q %+v %v", data, result, readErr)
	}
}

func TestCommandEnvironmentNamesItsWorkspace(t *testing.T) {
	t.Setenv("PWD", t.TempDir())
	directory := t.TempDir()
	executor := tools.Executor{Workspace: directory, Policy: tools.Policy{Exec: true}}
	output, err := tools.BoundWorkspaceForTest(t, executor).Execute(t.Context(), provider.ToolCall{Name: "run_command",
		Arguments: json.RawMessage(`{"argv":["/usr/bin/printenv","PWD"]}`)})
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		ExitCode int    `json:"exit_code"`
		Output   string `json:"output"`
	}
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatal(err)
	}
	if result.ExitCode != 0 || result.Output != directory+"\n" {
		t.Fatalf("child PWD does not name its workspace: %+v, want %q", result, directory)
	}
}

func TestCommandChild(t *testing.T) {
	socket := os.Getenv("BIV_CORE_COMMAND_TEST_SOCKET")
	if socket == "" {
		return
	}
	connection, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	unix, ok := connection.(*net.UnixConn)
	if !ok {
		t.Fatal("expected Unix connection")
	}
	file, err := unix.File()
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	child := exec.Command("/bin/cat")
	child.Stdin, child.Stdout = file, io.Discard
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(connection).Encode(child.Process.Pid); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestCommandCancellationKillsDescendantsHoldingOpenDescriptors(t *testing.T) {
	directory, err := os.MkdirTemp("/tmp", "biv-core-command-")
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
	t.Setenv("BIV_CORE_COMMAND_TEST_SOCKET", socket)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args, err := json.Marshal(struct {
		Argv    []string `json:"argv"`
		Timeout int      `json:"timeout_seconds"`
	}{[]string{binary, "-test.run=^TestCommandChild$"}, 10})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	bound := tools.BoundWorkspaceForTest(t, tools.Executor{Workspace: t.TempDir(), Policy: tools.Policy{Exec: true}})
	go func() {
		_, err := bound.Execute(ctx, provider.ToolCall{Name: "run_command", Arguments: args})
		done <- err
	}()
	connection, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if err := connection.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var descendant int
	if err := json.NewDecoder(connection).Decode(&descendant); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := syscall.Kill(descendant, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Error(err)
		}
	})
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("command did not report cancellation: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("command did not stop")
	}
	if _, err := connection.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("descendant retained the descriptor after cancellation: %v", err)
	}
}
