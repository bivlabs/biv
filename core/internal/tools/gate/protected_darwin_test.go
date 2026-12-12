package gate

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

type fixtureTrash func(*os.File, string) error

func (f fixtureTrash) Trash(dir *os.File, name string) error { return f(dir, name) }

func TestBatchTrashBindsRewrittenTargets(t *testing.T) {
	dir, trashDir := t.TempDir(), t.TempDir()
	for _, name := range []string{"before", "after"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ex := tools.Executor{Workspace: dir, Policy: tools.Policy{Write: true}}
	trash := fixtureTrash(func(stage *os.File, name string) error {
		return os.Rename(filepath.Join(stage.Name(), name), filepath.Join(trashDir, name))
	})
	g := Gate{Ports: Ports{
		CheckGoal: func() error { return nil }, Claim: func() (func(), error) { return func() {}, nil },
		PreToolUse: func(context.Context, provider.ToolCall) (hooks.Outcome, error) {
			return hooks.Outcome{UpdatedInput: []byte(`{"targets":[{"source":"after"}]}`), Decision: hooks.Allow}, nil
		},
		Assess:        func(context.Context, provider.ToolCall) tools.Assessment { return tools.Assessment{} },
		RecordActions: func([]tools.Action, string, string) error { return nil },
		AwaitApproval: func(_ context.Context, _ provider.ToolCall, d *tools.Danger) error {
			if !slices.Equal(d.Targets, []tools.ActionTarget{{Kind: "source", Value: "after"}, {Kind: "trash", Value: "after"}}) {
				t.Fatal(d)
			}
			return nil
		},
	}}
	call := provider.ToolCall{Name: "file_batch", Arguments: []byte(`{"targets":[{"source":"before"}]}`)}
	registered, err := tools.BindWorkspace(ex)
	if err != nil || registered.HasHandler(call.Name) {
		t.Fatalf("registered=%v err=%v", registered, err)
	}
	out, err := g.InvokeFileBatch(t.Context(), Policy{AllowWrite: true, ApprovalPolicy: "guarded"}, call, ex, nil, trash)
	after, trashErr := os.ReadFile(filepath.Join(trashDir, "after"))
	before, oldErr := os.ReadFile(filepath.Join(dir, "before"))
	_, absent := os.Lstat(filepath.Join(dir, "after"))
	if err != nil || !out.Attempted || trashErr != nil || oldErr != nil || string(after) != "after" || string(before) != "before" || !errors.Is(absent, os.ErrNotExist) {
		t.Fatalf("effect=%+v err=%v trash=%q/%v before=%q/%v after=%v", out, err, after, trashErr, before, oldErr, absent)
	}
}

func TestProtectedBatchUsesOnlyConfirmedPreimage(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source")
	if err := os.WriteFile(source, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	call := provider.ToolCall{ID: "move", Name: "file_batch", Arguments: []byte(`{"targets":[{"source":"source","destination":"dest"}]}`)}
	ex := tools.Executor{Workspace: dir, Policy: tools.Policy{Write: true}}
	var states []string
	effects := 0
	g := Gate{Ports: Ports{
		CheckGoal:     func() error { return nil },
		Assess:        func(context.Context, provider.ToolCall) tools.Assessment { return tools.Assessment{} },
		RecordActions: func([]tools.Action, string, string) error { return nil },
		PreToolUse: func(context.Context, provider.ToolCall) (hooks.Outcome, error) {
			return hooks.Outcome{Decision: hooks.Allow}, nil
		},
		PermissionRequest: func(context.Context, provider.ToolCall) (hooks.Outcome, error) {
			return hooks.Outcome{Decision: hooks.Allow}, nil
		},
		AwaitApproval: func(ctx context.Context, _ provider.ToolCall, d *tools.Danger) error {
			b := PendingConfirmation(ctx)
			want := []tools.ActionTarget{{Kind: "source", Value: "source"}, {Kind: "destination", Value: "dest"}}
			if b == nil || len(b.State) != sha256.Size*2 || !slices.Equal(d.Targets, want) {
				t.Fatalf("disclosure = %+v, binding = %+v", d, b)
			}
			states = append(states, b.State)
			if len(states) == 2 {
				return tools.ErrPermission
			}
			return nil
		},
		Claim: func() (func(), error) {
			if len(states) == 1 {
				if err := os.WriteFile(source, []byte("edited"), 0600); err != nil {
					return nil, err
				}
			}
			return func() {}, nil
		},
	}}
	p := Policy{ApprovalPolicy: "granted", AllowWrite: true}
	r, err := g.InvokeFileBatch(t.Context(), p, call, ex, nil, nil)
	if !errors.Is(err, tools.ErrPermission) || r.Attempted || len(states) != 2 || states[0] == states[1] {
		t.Fatalf("attempted=%v err=%v states=%v", r.Attempted, err, states)
	}
	if _, err := os.Stat(filepath.Join(dir, "dest")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination before approval: %v", err)
	}
	g.Post = func(_ provider.ToolCall, _ string, err error) {
		if err == nil {
			effects++
		}
	}
	r, err = g.InvokeFileBatch(t.Context(), p, call, ex, nil, nil)
	data, readErr := os.ReadFile(filepath.Join(dir, "dest"))
	if err != nil || !r.Attempted || len(states) != 3 || states[1] != states[2] ||
		effects != 1 || readErr != nil || sha256.Sum256(data) != sha256.Sum256([]byte("edited")) {
		t.Fatalf("attempted=%v err=%v effects=%d states=%v dest=%q,%v", r.Attempted, err, effects, states, data, readErr)
	}
}

func TestFreshConsentPreservesOrdinaryHookDecisions(t *testing.T) {
	for _, stage := range []string{"pre", "permission"} {
		t.Run(stage, func(t *testing.T) {
			var class string
			var choice hooks.Decision
			var asks, runs int
			g := Gate{BindConfirmations: true, Ports: Ports{
				Validate:       func(provider.ToolCall) error { return nil },
				WorkspaceGrant: func(string) registry.Grant { return registry.NoGrant },
				Assess: func(context.Context, provider.ToolCall) tools.Assessment {
					return tools.Assessment{Actions: []tools.Action{{Class: class}}}
				},
				RecordActions: func([]tools.Action, string, string) error { return nil },
				AwaitApproval: func(context.Context, provider.ToolCall, *tools.Danger) error { asks++; return nil },
				Run:           func(context.Context, provider.ToolCall) (string, error) { runs++; return "", nil },
			}}
			hook := func(context.Context, provider.ToolCall) (hooks.Outcome, error) {
				return hooks.Outcome{Decision: choice}, nil
			}
			if stage == "pre" {
				g.Ports.PreToolUse = hook
			} else {
				g.Ports.PermissionRequest = hook
			}
			p := Policy{ApprovalPolicy: "guarded"}
			call := provider.ToolCall{Name: "browser_act", Arguments: []byte(`{}`)}
			choice = hooks.Allow
			class = "browser_irreversible"
			if _, err := g.Invoke(t.Context(), p, call); err != nil || asks != 1 || runs != 1 {
				t.Fatalf("protected: %d/%d %v", asks, runs, err)
			}
			class = "git_push"
			if _, err := g.Invoke(t.Context(), p, call); err != nil || asks != 1 || runs != 2 {
				t.Fatalf("ordinary allow: %d/%d %v", asks, runs, err)
			}
			choice = hooks.Deny
			if _, err := g.Invoke(t.Context(), p, call); !errors.Is(err, tools.ErrPermission) || asks != 1 || runs != 2 {
				t.Fatalf("ordinary veto: %d/%d %v", asks, runs, err)
			}
		})
	}
}
