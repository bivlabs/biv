package core_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
)

func finishedProcess(t *testing.T, engine *core.Engine, id string) processes.Record {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for {
		record, changed, err := engine.Processes.Status(id)
		if err != nil {
			t.Fatal(err)
		}
		if record.State != processes.Running {
			return record
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("process %s did not finish", id)
		}
	}
}

func shellEngine(t *testing.T) (*core.Engine, func() []provider.Message) {
	t.Helper()
	t.Setenv("SHELL", "/bin/sh")
	var mu sync.Mutex
	var seen []provider.Message
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		mu.Lock()
		seen = append([]provider.Message(nil), in.Messages...)
		mu.Unlock()
		return provider.Turn{Text: "done"}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	return engine, func() []provider.Message {
		mu.Lock()
		defer mu.Unlock()
		return seen
	}
}

func TestAnOwnerShellCommandReachesTheNextRequestInFixedWords(t *testing.T) {
	engine, seen := shellEngine(t)
	input := request(t)
	shell, err := engine.StartShell(t.Context(), core.ShellRequest{RequestID: "bang", Workspace: input.Workspace,
		Command: "printf 'one\\ntwo\\n'; cat; exit 3"})
	if err != nil {
		t.Fatal(err)
	}
	if record := finishedProcess(t, engine, shell.ID); record.ExitCode == nil || *record.ExitCode != 3 {
		t.Fatalf("the command waited for input or ended as %+v", record)
	}
	input.ShellResults = []string{shell.ID}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("run ended %s: %s", final.State, final.Error)
	}
	messages := seen()
	want := "Ran `printf 'one\\ntwo\\n'; cat; exit 3`\n```\none\ntwo\n```\n\nCommand exited with code 3"
	if len(messages) != 2 || messages[0].Role != provider.User || messages[0].Content != want || messages[1].Content != input.Prompt {
		t.Fatalf("the model saw %+v", messages)
	}
	next := input
	next.RequestID, next.SessionID, next.ShellResults, next.Prompt = "later", run.SessionID, nil, "and now?"
	later, err := engine.Submit(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, later.ID)
	if messages := seen(); len(messages) < 4 || messages[0].Content != want {
		t.Fatalf("a later request of the session lost the result: %+v", messages)
	}
}

func TestAnOwnerShellResultKeepsTheTailOfLongOutput(t *testing.T) {
	engine, seen := shellEngine(t)
	input := request(t)
	var ids []string
	for _, command := range []string{"seq 1 2500", "head -c 60000 /dev/zero | tr '\\0' a"} {
		shell, err := engine.StartShell(t.Context(), core.ShellRequest{RequestID: "long-" + string(rune('a'+len(ids))),
			Workspace: input.Workspace, Command: command})
		if err != nil {
			t.Fatal(err)
		}
		finishedProcess(t, engine, shell.ID)
		ids = append(ids, shell.ID)
	}
	input.ShellResults = ids
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, run.ID)
	messages := seen()
	if len(messages) != 3 {
		t.Fatalf("the model saw %d messages", len(messages))
	}
	lines := messages[0].Content
	if !strings.HasPrefix(lines, "Ran `seq 1 2500`\n```\n501\n502\n") ||
		!strings.HasSuffix(lines, "2500\n```\n\n[Output truncated to its last 2000 lines or 50 KiB]") {
		t.Fatalf("2500 lines became %.80q ... %.80q", lines, lines[max(0, len(lines)-80):])
	}
	bytes := messages[1].Content
	if want := "```\n" + strings.Repeat("a", 50<<10) + "\n```"; !strings.Contains(bytes, want) ||
		!strings.HasSuffix(bytes, "[Output truncated to its last 2000 lines or 50 KiB]") {
		t.Fatalf("a 60000-byte line kept %d bytes", len(bytes))
	}
}

func TestAShellResultMustBeAFinishedOwnerCommandInTheRunsWorkspace(t *testing.T) {
	engine, seen := shellEngine(t)
	input := request(t)
	shell, err := engine.StartShell(t.Context(), core.ShellRequest{RequestID: "sleep", Workspace: input.Workspace, Command: "sleep 30"})
	if err != nil {
		t.Fatal(err)
	}
	input.ShellResults = []string{shell.ID}
	if _, err := engine.Submit(t.Context(), input); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("a running command was admitted: %v", err)
	}
	if err := engine.Processes.Cancel(shell.ID); err != nil {
		t.Fatal(err)
	}
	finishedProcess(t, engine, shell.ID)
	elsewhere := request(t)
	elsewhere.RequestID, elsewhere.ShellResults = "elsewhere", []string{shell.ID}
	if _, err := engine.Submit(t.Context(), elsewhere); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("another workspace's command was admitted: %v", err)
	}
	unknown := input
	unknown.RequestID, unknown.ShellResults = "unknown", []string{"NOPROCESS"}
	if _, err := engine.Submit(t.Context(), unknown); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("an unknown process was admitted: %v", err)
	}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, run.ID)
	if messages := seen(); len(messages) != 2 || messages[0].Content != "Ran `sleep 30`\n(no output)\n\n(command cancelled)" {
		t.Fatalf("the model saw %+v", messages)
	}
}

func TestAnOwnerShellCommandIsNotCheckedByTheAccidentGuard(t *testing.T) {
	engine, _ := shellEngine(t)
	input := request(t)
	shell, err := engine.StartShell(t.Context(), core.ShellRequest{RequestID: "guard", Workspace: input.Workspace,
		Command: "echo master.key"})
	if err != nil {
		t.Fatal(err)
	}
	if record := finishedProcess(t, engine, shell.ID); record.ExitCode == nil || *record.ExitCode != 0 {
		t.Fatalf("the owner's command ended as %+v", record)
	}
	view, _, err := engine.Processes.Snapshot(shell.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	for _, event := range view.Events {
		if event.Kind == "output" {
			output.Write(event.Data)
		}
	}
	if output.String() != "master.key\n" {
		t.Fatalf("the owner's command printed %q", output.String())
	}
}
