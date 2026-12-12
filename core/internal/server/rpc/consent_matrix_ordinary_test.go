package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

type matrixEditHook string

func (h matrixEditHook) ResolveHooks(context.Context, string, extport.Scope) ([]hooks.Hook, error) {
	return hooks.Parse([]byte(fmt.Sprintf(`{"hooks":{"PreToolUse":[{"matcher":"Edit|edit_file","hooks":[{"type":"command","command":"printf '%%s' '{\"decision\":\"%s\"}'"}]}]}}`, h)), hooks.User)
}

func TestConsentMatrixRow1Ordinary(t *testing.T) {
	for _, a := range []p.Attendance{p.Attended, p.Unattended} {
		for _, hook := range []string{"none", "allow", "deny"} {
			t.Run(string(a)+"/"+hook, func(t *testing.T) {
				ws := matrixDir(t)
				t.Setenv("HOME", ws)
				path := filepath.Join(ws, "note")
				if err := os.WriteFile(path, []byte("initial"), 0600); err != nil {
					t.Fatal(err)
				}
				cfg := core.Config{}
				if hook != "none" {
					cfg.ExtHooks = matrixEditHook(hook)
				}
				m := matrixStart(t, ws, a, cfg, provider.ToolCall{ID: "ordinary", Name: "edit_file", Arguments: []byte(`{"path":"note","old":"initial","new":"changed"}`)})
				evs := m.finish(t, func(a p.Approval) { t.Fatalf("ordinary edit requested %s", a.ID) })
				want := "changed"
				if hook == "deny" {
					want = "initial"
				}
				got, err := os.ReadFile(path)
				result := false
				for _, ev := range evs {
					if msg := ev.Message; msg != nil && msg.ToolCallID == "ordinary" {
						result = msg.IsError == (hook == "deny")
					}
				}
				if err != nil || string(got) != want || !result {
					t.Fatalf("file=%q result=%t err=%v", got, result, err)
				}
			})
		}
	}
}

type matrixNoHelper struct{ contacts atomic.Int32 }

func (h *matrixNoHelper) Ensure(context.Context) (*desktop.Client, error) {
	h.contacts.Add(1)
	return nil, fmt.Errorf("unexpected helper contact")
}

func TestConsentMatrixRow4Headless(t *testing.T) {
	ws := matrixDir(t)
	t.Setenv("HOME", ws)
	var calls []provider.ToolCall
	for i, name := range []string{"browser_act", "computer_act", "browser_act", "computer_act"} {
		calls = append(calls, provider.ToolCall{ID: fmt.Sprintf("attempt-%d", i), Name: name, Arguments: []byte(`{}`)})
	}
	helper := new(matrixNoHelper)
	m := matrixStart(t, ws, p.Unattended, core.Config{ExtHooks: allowApprovalHook{}, Helper: helper}, calls...)
	evs := m.finish(t, func(a p.Approval) { t.Fatalf("unexpected decision %s", a.ID) })
	refused := map[string]string{}
	for _, ev := range evs {
		if ev.Approval != nil || ev.Question != nil || ev.Computer != nil {
			t.Fatalf("unavailable action reached %s", ev.Kind)
		}
		if msg := ev.Message; msg != nil && msg.IsError {
			var r struct{ Refused, Class string }
			if json.Unmarshal([]byte(msg.Content), &r) == nil && r.Refused == "not_available" {
				refused[msg.ToolCallID] = r.Class
			}
		}
	}
	for _, c := range calls {
		if refused[c.ID] != c.Name {
			t.Fatalf("call=%s refusals=%v", c.ID, refused)
		}
	}
	if helper.contacts.Load() != 0 {
		t.Fatalf("helper contacts=%d", helper.contacts.Load())
	}
}
