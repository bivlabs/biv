package core_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
)

type commonClaudeStart struct {
	PID    int      `json:"pid"`
	Args   []string `json:"args"`
	System string   `json:"system"`
	Prompt string   `json:"prompt"`
}

func TestCommonClaudeProcess(t *testing.T) {
	if slices.Contains(os.Args, "common-bridge-fixture") {
		if err := claudecode.Pipe(os.Getenv(claudecode.BridgeSocketEnv), os.Getenv(claudecode.BridgeTokenEnv), os.Stdin, os.Stdout); err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
	if !slices.Contains(os.Args, "common-claude-fixture") {
		return
	}
	os.Exit(commonClaudeProcess())
}

func commonClaudeProcess() int {
	value := func(flag string) string {
		if i := slices.Index(os.Args, flag); i >= 0 && i+1 < len(os.Args) {
			return os.Args[i+1]
		}
		return ""
	}
	if slices.Contains(os.Args, "--version") {
		fmt.Println("2.1.308 (Synthetic Claude Code)")
		return 0
	}
	if slices.Contains(os.Args, "auth") && slices.Contains(os.Args, "status") {
		fmt.Println(`{"loggedIn":true,"email":"fixture@example.test","orgId":"fixture-org"}`)
		return 0
	}
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return 2
	}
	var incoming struct {
		Message struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &incoming) != nil {
		return 2
	}
	prompt := ""
	for _, block := range incoming.Message.Content {
		prompt += block.Text
	}
	system, err := os.ReadFile(value("--system-prompt-file"))
	if err != nil {
		return 2
	}
	logPath := os.Getenv("PP_COMMON_CLAUDE_LOG")
	prior, err := os.ReadFile(logPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return 2
	}
	starts := len(strings.FieldsFunc(string(prior), func(r rune) bool { return r == '\n' }))
	entry, err := json.Marshal(commonClaudeStart{os.Getpid(), os.Args[1:], string(system), prompt})
	if err != nil {
		return 2
	}
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return 2
	}
	_, writeErr := log.Write(append(entry, '\n'))
	if errors.Join(writeErr, log.Close()) != nil {
		return 2
	}
	out := json.NewEncoder(os.Stdout)
	emit := func(v any) {
		if out.Encode(v) != nil {
			os.Exit(2)
		}
	}
	session := fmt.Sprintf("fixture-session-%d", starts+1)
	emit(map[string]any{"type": "system", "subtype": "init", "session_id": session})
	emit(map[string]any{"type": "user", "isReplay": true, "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": prompt}}}})
	assistant := func(id string, block map[string]any) {
		emit(map[string]any{"type": "assistant", "message": map[string]any{"id": id, "content": []any{block}, "usage": map[string]any{"input_tokens": 1, "output_tokens": 1}}})
	}
	finish := func(text string) {
		assistant("final", map[string]any{"type": "text", "text": text})
		emit(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": text, "session_id": session})
	}
	if starts > 0 {
		finish("Replacement process completed.")
		return 0
	}
	var config struct {
		Servers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	data, err := os.ReadFile(value("--mcp-config"))
	if err != nil || json.Unmarshal(data, &config) != nil {
		return 2
	}
	server := config.Servers["biv"]
	bridge := exec.Command(server.Command, server.Args...)
	bridge.Env = os.Environ()
	for key, value := range server.Env {
		bridge.Env = append(bridge.Env, key+"="+value)
	}
	to, err := bridge.StdinPipe()
	if err != nil {
		return 2
	}
	from, err := bridge.StdoutPipe()
	if err != nil {
		return 2
	}
	if bridge.Start() != nil {
		return 2
	}
	defer func() { to.Close(); bridge.Process.Kill(); bridge.Wait() }()
	interrupted, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { <-interrupted.Done(); bridge.Process.Kill(); os.Exit(0) }()
	replies := bufio.NewScanner(from)
	replies.Buffer(make([]byte, 64<<10), 4<<20)
	call := func(id int, method string, params any) bool {
		data, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		if err != nil {
			return false
		}
		if _, err := to.Write(append(data, '\n')); err != nil {
			return false
		}
		for replies.Scan() {
			var reply struct {
				ID int `json:"id"`
			}
			if json.Unmarshal(replies.Bytes(), &reply) == nil && reply.ID == id {
				return true
			}
		}
		return false
	}
	if !call(1, "initialize", map[string]any{"protocolVersion": "2025-06-18"}) || !call(2, "tools/list", map[string]any{}) {
		return 2
	}
	args := map[string]any{"argv": []string{"/bin/sh", "once.sh"}, "timeout_seconds": 15}
	assistant("working", map[string]any{"type": "text", "text": "The original assistant message stays visible."})
	assistant("working", map[string]any{"type": "tool_use", "id": "effect-once", "name": "mcp__biv__run_command", "input": args})
	if !call(3, "tools/call", map[string]any{"name": "run_command", "arguments": args, "_meta": map[string]any{"claudecode/toolUseId": "effect-once"}}) {
		return 2
	}
	finish("The old process continued.")
	return 0
}

func TestCommonMemoryClaudeToolPauseRebuildsWithoutRepeatingEffects(t *testing.T) {
	for _, change := range []string{"withdraw", "receiver-off", "changed-set"} {
		t.Run(change, func(t *testing.T) {
			f := newCommonRuntimeFixture(t)
			f.apply(t, "confirm", "consent")
			var declaration core.MemoryApplicabilityItem
			var declarationKey memory.ControlKey
			if change == "changed-set" {
				entry, source := f.seed(t, "new-boundary", "boundary", "Keep synthetic command receipts in the report.")
				declarationKey = memory.ControlKey{Workspace: entry.Workspace, SessionID: string(source.SessionID)}
				view, err := f.engine.ListMemoryApplicability(t.Context(), core.MemoryApplicabilityQuery{ControlKey: declarationKey, LocalUID: entry.Metadata.UID, LocalRevision: entry.Revision}, f.access)
				if err != nil || len(view.Items) != 1 {
					t.Fatalf("extra declaration: %+v %v", view, err)
				}
				declaration = view.Items[0]
			}
			root, err := os.MkdirTemp("/private/tmp", "pp-common-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(root); err != nil {
					t.Error(err)
				}
			})
			logPath := filepath.Join(root, "starts.jsonl")
			t.Setenv("PP_COMMON_CLAUDE_LOG", logPath)
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			wrapper := filepath.Join(root, "claude-fixture")
			if err := os.WriteFile(wrapper, []byte("#!/bin/sh\nexec "+strconv.Quote(executable)+" -test.run=^TestCommonClaudeProcess$ -- common-claude-fixture \"$@\"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			client, err := claudecode.New(claudecode.Config{Executable: wrapper, Directory: filepath.Join(root, "claude"), Bridge: []string{executable, "-test.run=^TestCommonClaudeProcess$", "--", "common-bridge-fixture"}, Silence: 10 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := client.Close(); err != nil {
					t.Error(err)
				}
			})
			f.restart(t, func(config *core.Config) { config.Backends[provider.Anthropic] = client })
			if change == "changed-set" {
				state, err := f.engine.Memory.ApplicabilitySnapshot()
				if err != nil {
					t.Fatal(err)
				}
				for _, entry := range state.Entries {
					if entry.Metadata.Type == "boundary" {
						view, err := f.engine.ListMemoryApplicability(t.Context(), core.MemoryApplicabilityQuery{ControlKey: declarationKey, LocalUID: entry.Metadata.UID, LocalRevision: entry.Revision}, f.access)
						if err != nil {
							t.Fatal(err)
						}
						declaration = view.Items[0]
					}
				}
			}
			input := request(t)
			input.RequestID, input.Provider, input.Auth, input.Model = "claude", provider.Anthropic, provider.OAuth, "fixture"
			input.MemoryScope, input.AllowExec, input.MaxTurns, input.Timeout = "user", true, 2, 30
			input.Prompt = "Keep this literal sentence in my request: " + commonFixtureText
			fifo := filepath.Join(input.Workspace, "release.fifo")
			if err := syscall.Mkfifo(fifo, 0600); err != nil {
				t.Fatal(err)
			}
			gate, err := os.OpenFile(fifo, os.O_RDWR, 0600)
			if err != nil {
				t.Fatal(err)
			}
			defer gate.Close()
			if err := os.WriteFile(filepath.Join(input.Workspace, "once.sh"), []byte("printf 'effect\n' >> effects.txt\nIFS= read -r gate < release.fifo\nprintf 'durable-tool-result'\n"), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			run, err := f.engine.Submit(ctx, input)
			if err != nil {
				t.Fatal(err)
			}
			started := false
			for !started {
				current, events, changed, err := f.engine.Snapshot(run.ID, 0)
				if err != nil {
					t.Fatal(err)
				}
				for _, event := range events {
					if event.Kind == "tool_started" && event.ToolCall != nil && event.ToolCall.ID == "effect-once" {
						started = true
					}
				}
				if started {
					break
				}
				if current.State != core.Running {
					t.Fatalf("Claude never reached its tool pause: %s", current.Error)
				}
				select {
				case <-changed:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			switch change {
			case "withdraw":
				f.apply(t, "withdraw", "withdraw")
			case "receiver-off":
				_, err = f.engine.ChangeMemoryControl(ctx, memory.ControlChange{ControlKey: memory.ControlKey{Workspace: input.Workspace, SessionID: string(run.SessionID)}, RequestID: "off", Mode: memory.MemoryOff}, core.MemoryControlAccess{User: true})
				if err != nil {
					t.Fatal(err)
				}
			case "changed-set":
				f.decideItem(t, declarationKey, declaration, "declare", "new-boundary")
			}
			if _, err := io.WriteString(gate, "continue\n"); err != nil {
				t.Fatal(err)
			}
			if done := completed(t, f.engine, run.ID); done.State != core.Completed {
				t.Fatalf("rebuilt Claude run failed: %s", done.Error)
			}
			data, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatal(err)
			}
			var starts []commonClaudeStart
			for _, line := range bytes.Split(bytes.TrimSpace(data), []byte{'\n'}) {
				var entry commonClaudeStart
				if err := json.Unmarshal(line, &entry); err != nil {
					t.Fatal(err)
				}
				starts = append(starts, entry)
			}
			if len(starts) != 2 {
				t.Fatalf("live Claude System was not replaced: process starts=%d", len(starts))
			}
			if !strings.Contains(starts[0].System, commonFixtureText) || slices.Contains(starts[1].Args, "--resume") {
				t.Fatal("initial common context or portable restart is incorrect")
			}
			if change == "changed-set" {
				if !strings.Contains(starts[1].System, commonFixtureText) || !strings.Contains(starts[1].System, "Keep synthetic command receipts") {
					t.Fatal("replacement lost current common set")
				}
			} else if strings.Contains(starts[1].System, commonFixtureText) {
				t.Fatal("stale common System survived process replacement")
			}
			for _, text := range []string{input.Prompt, "The original assistant message stays visible.", "durable-tool-result"} {
				if !strings.Contains(starts[1].Prompt, text) {
					t.Fatalf("portable rebuild lost original conversation/tool text %q", text)
				}
			}
			if err := syscall.Kill(starts[0].PID, 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("old Claude process survived: %v", err)
			}
			effects, err := os.ReadFile(filepath.Join(input.Workspace, "effects.txt"))
			if err != nil || string(effects) != "effect\n" {
				t.Fatalf("effect was repeated or lost: %q %v", effects, err)
			}
			_, events, _, err := f.engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			drops, requests, checks := 0, 0, 0
			lastBudgetBytes := 0
			for _, event := range events {
				if event.Kind == "context_provider_state_dropped" {
					drops++
					if event.Checkpoint == nil || event.Checkpoint.Reason != "memory_applicability_changed" {
						t.Fatal("common change fabricated a provider rejection")
					}
				}
				if event.Kind == "model_request" {
					requests++
					if requests == 2 {
						observed := event.ModelRequest
						actualBytes := observed.SystemBytes + observed.ToolsJSONBytes + observed.MessagesJSONBytes
						if lastBudgetBytes != actualBytes {
							t.Fatalf("rebuilt input was not recounted in full: budget=%d actual=%d", lastBudgetBytes, actualBytes)
						}
					}
				}
				if event.Kind == "context_check" {
					checks++
					lastBudgetBytes = event.Context.Bytes
				}
				if event.Recovery != nil && event.Recovery.FailureReason == "provider_state_rejected" {
					t.Fatal("no provider rejection occurred")
				}
			}
			if drops != 1 || requests != 2 || checks < 2 {
				t.Fatalf("replacement/recount observations: drops=%d requests=%d checks=%d", drops, requests, checks)
			}
		})
	}
}
