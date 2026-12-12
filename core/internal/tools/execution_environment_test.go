package tools_test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/execenv"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestResolutionAndCommandUseTheSameLiveProjectSearch(t *testing.T) {
	workspace, base := t.TempDir(), t.TempDir()
	t.Setenv("OPENAI_API_KEY", "must-not-leak")
	t.Setenv("PYTHONUNBUFFERED", "0")
	enginePath := os.Getenv("PATH")
	recorder := &receiptRecorder{}
	executor := recorder.executor(workspace)
	executor.ExecutionPath = &base
	global := filepath.Join(base, "cloudflared")
	if err := os.Symlink("/usr/bin/printenv", global); err != nil {
		t.Fatal(err)
	}
	resolve := func(name string) execenv.Resolution {
		t.Helper()
		args, _ := json.Marshal(map[string]string{"name": name})
		text, err := tools.BoundWorkspaceForTest(t, executor).Execute(t.Context(), provider.ToolCall{Name: "resolve_command", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		var result execenv.Resolution
		if err := json.Unmarshal([]byte(text), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	if got := resolve("cloudflared"); got.Status != execenv.Found || got.Executable != global || got.Source != "path" {
		t.Fatalf("PATH fixture was not found: %+v", got)
	}
	if got := resolve("wrangler"); got.Status != execenv.NotFound {
		t.Fatalf("uninstalled project command: %+v", got)
	}
	local := filepath.Join(workspace, "node_modules", ".bin", "wrangler")
	if err := os.MkdirAll(filepath.Dir(local), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, []byte("#!/bin/sh\nprintf ran > marker\nprintf '%s\\n%s\\n%s\\n%s' \"$PATH\" \"$PWD\" \"${OPENAI_API_KEY-unset}\" \"$PYTHONUNBUFFERED\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	got := resolve("wrangler")
	if got.Status != execenv.Found || got.Executable != local || got.Source != "project" || got.Workspace != workspace {
		t.Fatalf("new project install was not discovered: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(workspace, "marker")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("metadata lookup executed a command: %v", err)
	}
	text, err := runCommand(t.Context(), t, executor, []string{"wrangler"})
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Output   string `json:"output"`
		ExitCode int    `json:"exit_code"`
	}
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatal(err)
	}
	if result.ExitCode != 0 || result.Output != got.SearchPath+"\n"+workspace+"\nunset\n0" {
		t.Fatalf("lookup and child environment disagree: %s", text)
	}
	if receipt := onlyReceipt(t, recorder.finished); receipt.Executable != got.Executable {
		t.Fatalf("ran a different executable: %+v", receipt)
	}
	if os.Getenv("PATH") != enginePath {
		t.Fatal("command changed the runtime PATH")
	}
	for name, args := range map[string]string{
		"resolve_command": `{"name":"wrangler","execution_path":"/bin"}`,
		"run_command":     `{"argv":["wrangler"],"execution_path":"/bin"}`,
	} {
		if _, err := tools.BoundWorkspaceForTest(t, executor).Execute(t.Context(), provider.ToolCall{Name: name, Arguments: json.RawMessage(args)}); !errors.Is(err, tools.ErrArguments) {
			t.Fatalf("%s accepted a model environment override: %v", name, err)
		}
	}
	executor.Policy.Exec = false
	for _, definition := range tools.BoundWorkspaceForTest(t, executor).Definitions() {
		if definition.Name == "resolve_command" {
			t.Fatal("read-only model was offered command discovery")
		}
	}
	if _, err := tools.BoundWorkspaceForTest(t, executor).Execute(t.Context(), provider.ToolCall{Name: "resolve_command", Arguments: json.RawMessage(`{"name":"wrangler"}`)}); !errors.Is(err, tools.ErrPermission) {
		t.Fatalf("discovery bypassed exec permission: %v", err)
	}
}

func TestLaunchErrorsDoNotInventExitOrAuthenticationResults(t *testing.T) {
	for _, name := range []string{"missing", "mode", "relative", "interpreter", "exited"} {
		t.Run(name, func(t *testing.T) {
			workspace, base := t.TempDir(), t.TempDir()
			recorder := &receiptRecorder{}
			executor := recorder.executor(workspace)
			argv := []string{"tool"}
			code := execenv.NotFound
			switch name {
			case "mode":
				if err := os.WriteFile(filepath.Join(base, "tool"), []byte("no execution"), 0600); err != nil {
					t.Fatal(err)
				}
				code = execenv.NotExecutable
			case "relative":
				base = ":" + base
				if err := os.WriteFile(filepath.Join(workspace, "tool"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
					t.Fatal(err)
				}
				code = execenv.UnsafePath
			case "interpreter":
				if err := os.WriteFile(filepath.Join(base, "tool"), []byte("#!"+filepath.Join(workspace, "missing-interpreter")+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
				code = execenv.LaunchFailed
			case "exited":
				argv = []string{"/bin/sh", "-c", "printf 'authentication failed: not found' >&2; exit 23"}
			}
			executor.ExecutionPath = &base
			text, err := runCommand(t.Context(), t, executor, argv)
			if err == nil {
				t.Fatal("expected a failed command")
			}
			var result struct {
				ExitCode    *int                 `json:"exit_code"`
				Output      string               `json:"output"`
				LaunchError *execenv.LaunchError `json:"launch_error"`
			}
			if err := json.Unmarshal([]byte(text), &result); err != nil {
				t.Fatalf("failure lost structured output: %q: %v", text, err)
			}
			receipt := onlyReceipt(t, recorder.finished)
			if name == "exited" {
				if result.ExitCode == nil || *result.ExitCode != 23 || result.LaunchError != nil ||
					result.Output != "authentication failed: not found" || receipt.Outcome != tools.CommandOutcomeExited {
					t.Fatalf("actual program failure was reclassified: %s %+v", text, receipt)
				}
				return
			}
			if result.ExitCode != nil || result.LaunchError == nil || result.LaunchError.Code != code ||
				receipt.ExitCode != nil || receipt.Outcome != tools.CommandOutcomeLaunchFailed {
				t.Fatalf("prelaunch failure was not explicit: %s %+v", text, receipt)
			}
			if name == "relative" && !errors.Is(err, exec.ErrDot) {
				t.Fatalf("relative PATH lost ErrDot: %v", err)
			}
			if !strings.Contains(err.Error(), "launch command") {
				t.Fatalf("original launch context was lost: %v", err)
			}
		})
	}
}
