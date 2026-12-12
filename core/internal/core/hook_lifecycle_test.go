package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/provider"
)

type admittedHooks []hooks.Hook

func (h admittedHooks) ResolveHooks(context.Context, string, extport.Scope) ([]hooks.Hook, error) {
	return h, nil
}

func hookEngine(t *testing.T, b provider.Backend, h admittedHooks) (*core.Engine, func()) {
	t.Helper()
	e, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: b}, ExtHooks: h})
	if err != nil {
		t.Fatal(err)
	}
	closeEngine := sync.OnceFunc(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(closeEngine)
	return e, closeEngine
}

func hookInputs(t *testing.T, dir string) []hooks.Input {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "hook-inputs"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var inputs []hooks.Input
	for line := range strings.Lines(string(b)) {
		var in hooks.Input
		if err := json.Unmarshal([]byte(line), &in); err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, in)
	}
	return inputs
}

func hookSubmit(t *testing.T, e *core.Engine, q core.Request) core.Run {
	t.Helper()
	run, err := e.Submit(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

const captureHook = `/bin/cat >> hook-inputs; `

func TestPermissionRequestHookDecidesBeforeApproval(t *testing.T) {
	for _, tc := range []struct {
		origin hooks.Origin
		answer string
		ask    bool
	}{
		{hooks.User, "allow", false}, {hooks.Project, "allow", false},
		{hooks.Plugin, "allow", true}, {hooks.Plugin, "deny", false}, {hooks.User, "ask", true},
	} {
		t.Run(string(tc.origin)+"/"+tc.answer, func(t *testing.T) {
			q := request(t)
			q.Loop = core.LoopRequest{Version: 1, Reads: 4}
			if err := os.WriteFile(filepath.Join(q.Workspace, "note"), []byte("read receipt"), 0600); err != nil {
				t.Fatal(err)
			}
			e, _ := hookEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				for _, m := range in.Messages {
					if m.ToolCallID == "read" {
						if tc.answer == "deny" && (!m.IsError || !strings.Contains(m.Content, "hook reason")) ||
							tc.answer != "deny" && (m.IsError || m.Content != "read receipt") {
							return provider.Turn{}, fmt.Errorf("unexpected read result: %+v", m)
						}
						return provider.Turn{Text: "done"}, nil
					}
				}
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "read", Name: "read_file", Arguments: []byte(`{"path":"note"}`)}}}, nil
			}}, admittedHooks{
				{Event: hooks.PreToolUse, Origin: hooks.User, Command: `printf '%s' '{"decision":"ask"}'`, Timeout: 2 * time.Second},
				{Event: hooks.PermissionRequest, Origin: tc.origin, Command: captureHook + fmt.Sprintf(`printf '%%s' '{"decision":"%s","reason":"hook reason"}'`, tc.answer), Timeout: 2 * time.Second},
			})
			r := hookSubmit(t, e, q)
			if tc.ask {
				ev := runEvent(t, e, r.ID, func(ev core.Event) bool { return ev.Kind == "approval_requested" })
				if len(hookInputs(t, q.Workspace)) != 1 {
					t.Fatal("approval requested before the hook ran")
				}
				if _, err := e.DecideApproval(t.Context(), r.ID, approvalInput(ev, "approve")); err != nil {
					t.Fatal(err)
				}
			}
			if r = completed(t, e, r.ID); r.State != core.Completed {
				t.Fatal(r.Error)
			}
			seen := hookInputs(t, q.Workspace)
			if len(seen) != 1 || seen[0].ToolName != "Read" || seen[0].ToolUseID != "read" || string(seen[0].ToolInput) != `{"file_path":"note"}` {
				t.Fatalf("permission hook deliveries: %+v", seen)
			}
			_, events, _, err := e.Snapshot(r.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			asks := 0
			for _, ev := range events {
				if ev.Kind == "approval_requested" {
					asks++
				}
			}
			if tc.ask && asks != 1 || !tc.ask && asks != 0 {
				t.Fatalf("approval requests: %d", asks)
			}
		})
	}
}

func TestLegacyApprovalSkipsPermissionRequestHook(t *testing.T) {
	q := request(t)
	q.AllowWrite, q.ApprovalPolicy = true, "ask"
	e, _ := hookEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		for _, m := range in.Messages {
			if m.ToolCallID == "write" {
				return provider.Turn{Text: "done"}, nil
			}
		}
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: []byte(`{"path":"note","content":"ok"}`)}}}, nil
	}}, admittedHooks{{Event: hooks.PermissionRequest, Origin: hooks.User, Command: captureHook + `exit 2`, Timeout: time.Second}})
	r := hookSubmit(t, e, q)
	ev := runEvent(t, e, r.ID, func(ev core.Event) bool { return ev.Kind == "approval_requested" })
	if _, err := e.DecideApproval(t.Context(), r.ID, approvalInput(ev, "approve")); err != nil {
		t.Fatal(err)
	}
	if r = completed(t, e, r.ID); r.State != core.Completed || len(hookInputs(t, q.Workspace)) != 0 {
		t.Fatalf("legacy approval did not remain independent: %+v", r)
	}
}

func TestSessionEndHookQuitReplayAndCloseBeforeCancel(t *testing.T) {
	started := make(chan struct{}, 1)
	shutdown := request(t)
	e, closeEngine := hookEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		switch latestUser(in) {
		case "quit", "shutdown":
			started <- struct{}{}
			<-ctx.Done()
			if latestUser(in) == "shutdown" {
				if _, err := os.Stat(filepath.Join(shutdown.Workspace, "hook-inputs")); err != nil {
					t.Errorf("shutdown cancelled the run before SessionEnd: %v", err)
				}
			}
			return provider.Turn{}, ctx.Err()
		}
		return provider.Turn{Text: "done"}, nil
	}}, admittedHooks{{Event: hooks.SessionEnd, Origin: hooks.User, Command: captureHook + `exit 2`, Timeout: time.Second}})

	q := request(t)
	q.Loop.Version, q.Prompt = 1, "quit"
	first := hookSubmit(t, e, q)
	waitStarted(t, started)
	for range 2 {
		receipt, err := e.Quit(t.Context(), core.Quit{RequestID: "quit", Workspace: q.Workspace})
		if err != nil || len(receipt.Sessions) != 1 || receipt.Sessions[0].RunID != first.ID {
			t.Fatalf("quit receipt: %+v, %v", receipt, err)
		}
	}
	completed(t, e, first.ID)
	q.SessionID, q.RequestID, q.Prompt = first.SessionID, "next", "continue"
	completed(t, e, hookSubmit(t, e, q).ID)
	legacy := request(t)
	legacy.Loop.Version, legacy.RequestID = 1, "superseded"
	old := completed(t, e, hookSubmit(t, e, legacy).ID)
	legacy.SessionID, legacy.RequestID, legacy.Loop = old.SessionID, "legacy", core.LoopRequest{}
	completed(t, e, hookSubmit(t, e, legacy).ID)
	shutdown.Loop.Version, shutdown.RequestID, shutdown.Prompt = 1, "shutdown", "shutdown"
	last := hookSubmit(t, e, shutdown)
	waitStarted(t, started)
	closeEngine()
	a, b := hookInputs(t, q.Workspace), hookInputs(t, shutdown.Workspace)
	if len(a) != 2 || a[0].Reason != "quit" || a[1].Reason != "shutdown" || a[0].SessionID != string(first.SessionID) ||
		len(b) != 1 || b[0].Reason != "shutdown" || b[0].SessionID != string(last.SessionID) || len(hookInputs(t, legacy.Workspace)) != 0 {
		t.Fatalf("SessionEnd deliveries: continued %v, shutdown %v", a, b)
	}
}
