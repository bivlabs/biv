package processes_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/processes"
)

func TestProcessEnvironmentNamesItsWorkspace(t *testing.T) {
	for _, mode := range []string{"pipe", "pty"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("PWD", t.TempDir())
			m := manager(t)
			owner := processes.Owner{RunID: "run", SessionID: "session", Workspace: t.TempDir()}
			request := processes.Start{RequestID: "pwd", Argv: []string{"/usr/bin/printenv", "PWD"}, Timeout: 5}
			if mode == "pty" {
				request.PTY, request.Cols, request.Rows = true, 80, 24
			}
			record, err := m.Start(t.Context(), owner, request)
			if err != nil {
				t.Fatal(err)
			}
			view := observe(t, m, record.ID, func(view processes.View) bool {
				return view.Process.State != processes.Running
			})
			got := strings.TrimRight(string(output(view)), "\r\n")
			if view.Process.State != processes.Completed || view.Process.ExitCode == nil ||
				*view.Process.ExitCode != 0 || got != owner.Workspace {
				t.Fatalf("child PWD does not name its workspace: state=%s output=%q, want %q",
					view.Process.State, got, owner.Workspace)
			}
		})
	}
}

func TestPipeAndPTYResolveTheSameFrozenPath(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		t.Run(map[bool]string{false: "pipe", true: "pty"}[terminal], func(t *testing.T) {
			base, workspace := t.TempDir(), t.TempDir()
			if err := os.Symlink("/usr/bin/printenv", filepath.Join(base, "cloudflared")); err != nil {
				t.Fatal(err)
			}
			m := manager(t)
			owner := processes.Owner{RunID: "path", Workspace: workspace, ExecutionPath: &base}
			request := processes.Start{RequestID: "path", Argv: []string{"cloudflared", "PATH"}, Timeout: 5}
			if terminal {
				request.PTY, request.Cols, request.Rows = true, 80, 24
			}
			record, err := m.Start(t.Context(), owner, request)
			if err != nil {
				t.Fatal(err)
			}
			view := observe(t, m, record.ID, func(v processes.View) bool { return v.Process.State != processes.Running })
			want := strings.Join([]string{filepath.Join(workspace, ".venv", "bin"),
				filepath.Join(workspace, "venv", "bin"), filepath.Join(workspace, "node_modules", ".bin"), base}, ":")
			if view.Process.ExitCode == nil || *view.Process.ExitCode != 0 ||
				strings.TrimRight(string(output(view)), "\r\n") != want || record.ExecutionPath == nil || *record.ExecutionPath != base {
				t.Fatalf("process did not share resolver/environment: %+v %q", view.Process, output(view))
			}
			sameValue := base
			owner.ExecutionPath = &sameValue
			again, err := m.Start(t.Context(), owner, request)
			if err != nil || again.ID != record.ID {
				t.Fatalf("owner compared pointer identity: %+v %v", again, err)
			}
			*record.ExecutionPath, *record.Owner.ExecutionPath = "changed", "changed"
			sameValue = "changed"
			saved, _, err := m.Status(record.ID)
			if err != nil || *saved.ExecutionPath != base || *saved.Owner.ExecutionPath != base {
				t.Fatalf("returned process mutated the journal: %+v %v", saved, err)
			}
		})
	}
}

func TestProcessRetryAndRestartKeepOriginalEnvironmentIdentity(t *testing.T) {
	directory, workspace, base := t.TempDir(), t.TempDir(), t.TempDir()
	command := filepath.Join(base, "cloudflared")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf x >> count\nprintf original\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", base)
	m, err := processes.New(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	owner := processes.Owner{RunID: "run", Workspace: workspace}
	request := processes.Start{RequestID: "start", Argv: []string{"cloudflared"}, Timeout: 5}
	record, err := m.Start(t.Context(), owner, request)
	if err != nil {
		t.Fatal(err)
	}
	view := observe(t, m, record.ID, func(v processes.View) bool { return v.Process.State != processes.Running })
	if string(output(view)) != "original" || view.Process.ExitCode == nil || *view.Process.ExitCode != 0 {
		t.Fatalf("initial command failed: %+v %q", view.Process, output(view))
	}
	t.Setenv("PATH", t.TempDir())
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m, err = processes.New(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	again, err := m.Start(t.Context(), owner, request)
	if err != nil || again.ID != record.ID || again.Owner.ExecutionPath != nil ||
		again.ExecutionPath == nil || *again.ExecutionPath != base {
		t.Fatalf("retry after restart recaptured PATH: %+v %v", again, err)
	}
	if count, err := os.ReadFile(filepath.Join(workspace, "count")); err != nil || string(count) != "x" {
		t.Fatalf("retry executed the command again: %q %v", count, err)
	}
	owner.ExecutionPath = &base
	if _, err := m.Start(t.Context(), owner, request); !errors.Is(err, processes.ErrConflict) {
		t.Fatalf("changed request environment replayed old receipt: %v", err)
	}
}
