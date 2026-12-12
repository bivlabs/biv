package gate

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func replacementGate(t *testing.T, ex tools.Executor) Gate {
	t.Helper()
	b := workspaceBinding(t, ex)
	return Gate{BindConfirmations: true, workspace: ex.Workspace, Ports: Ports{
		Validate: b.Validate, WorkspaceGrant: b.WorkspaceGrant, Assess: ex.Assess, Replacement: ex.PrepareReplacement,
		CheckGoal: func() error { return nil }, Claim: func() (func(), error) { return func() {}, nil },
		RecordActions: func([]tools.Action, string, string) error { return nil }, Run: b.Execute,
		PreToolUse: func(context.Context, provider.ToolCall) (hooks.Outcome, error) {
			return hooks.Outcome{Decision: hooks.Allow}, nil
		},
		AwaitApproval: func(context.Context, provider.ToolCall, *tools.Danger) error { return tools.ErrPermission },
	}}
}

func TestReplacementOwnership(t *testing.T) {
	ex := tools.Executor{Workspace: t.TempDir(), CreationDir: t.TempDir(), Policy: tools.Policy{Write: true}}
	g := replacementGate(t, ex)
	p := Policy{ApprovalPolicy: "granted", AllowWrite: true}
	path := filepath.Join(ex.Workspace, "note")
	apply := func(name, args string, protected bool) {
		t.Helper()
		r, err := g.Invoke(t.Context(), p, provider.ToolCall{ID: "fixture", Name: name, Arguments: []byte(args)})
		if protected && (!errors.Is(err, tools.ErrPermission) || r.Attempted) || !protected && (err != nil || !r.Attempted) {
			t.Fatalf("%s protected=%v attempted=%v err=%v", name, protected, r.Attempted, err)
		}
	}
	const write = `{"path":"note","content":"first"}`
	apply("write_file", write, false)
	g = replacementGate(t, ex)
	apply("write_file", `{"path":"note","content":"second"}`, false)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	apply("write_file", write, false)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	apply("write_file", write, true)
	apply("edit_file", `{"path":"note","old":"other","new":"edited"}`, false)
	apply("write_file", write, true)
	if data, err := os.ReadFile(path); err != nil || string(data) != "edited" {
		t.Fatalf("file=%q err=%v", data, err)
	}
}

func TestUnattendedReplacementHold(t *testing.T) {
	for _, name := range []string{"write_file", "append_file"} {
		t.Run(name, func(t *testing.T) {
			ex := tools.Executor{Workspace: t.TempDir(), Policy: tools.Policy{Write: true}}
			path := filepath.Join(ex.Workspace, "note")
			if err := os.WriteFile(path, []byte("person"), 0600); err != nil {
				t.Fatal(err)
			}
			g := replacementGate(t, ex)
			writes := 0
			asked := false
			g.Ports.AwaitApproval = func(ctx context.Context, call provider.ToolCall, danger *tools.Danger) error {
				c := PendingConfirmation(ctx)
				asked = call.ID == "replace" && c != nil && c.State != "" && danger.Class == tools.ReplaceFileClass &&
					slices.Equal(danger.Targets, []tools.ActionTarget{{Kind: "path", Value: "note"}})
				return tools.ErrPermission
			}
			g.Ports.Run = func(context.Context, provider.ToolCall) (string, error) { writes++; return "", nil }
			args := `{"path":"note","content":"new"}`
			if name == "append_file" {
				args = fmt.Sprintf(`{"path":"note","content":"new","restore_baseline":true,"expected_sha256":"%x"}`, sha256.Sum256([]byte("person")))
			}
			r, err := g.Invoke(t.Context(), Policy{Unattended: true, DeclaredRoot: true, AllowWrite: true, ApprovalPolicy: "granted"},
				provider.ToolCall{ID: "replace", Name: name, Arguments: []byte(args)})
			data, readErr := os.ReadFile(path)
			if !asked || !errors.Is(err, tools.ErrPermission) ||
				r.Attempted || writes != 0 || readErr != nil || string(data) != "person" {
				t.Fatalf("asked=%v attempted=%v err=%v writes=%d file=%q/%v", asked, r.Attempted, err, writes, data, readErr)
			}
		})
	}
}

func TestReplacementChangedInsideWriter(t *testing.T) {
	for _, kind := range []string{"existing", "absent"} {
		t.Run(kind, func(t *testing.T) {
			exists := kind == "existing"
			ex := tools.Executor{Workspace: t.TempDir(), Policy: tools.Policy{Write: true}}
			path := filepath.Join(ex.Workspace, "note")
			if exists {
				if err := os.WriteFile(path, []byte("initial"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ex.FileStarted = func(*os.Root, string, string, string) (tools.FileWriteHooks, error) {
				return tools.FileWriteHooks{Check: func() error { return os.WriteFile(path, []byte("person"), 0600) }}, nil
			}
			g := replacementGate(t, ex)
			var asked []string
			g.Ports.AwaitApproval = func(ctx context.Context, _ provider.ToolCall, _ *tools.Danger) error {
				asked = append(asked, PendingConfirmation(ctx).State)
				if exists && len(asked) == 1 {
					return nil
				}
				return tools.ErrPermission
			}
			r, err := g.Invoke(t.Context(), Policy{AllowWrite: true}, provider.ToolCall{Name: "write_file", Arguments: []byte(`{"path":"note","content":"new"}`)})
			data, readErr := os.ReadFile(path)
			if r.Attempted || !errors.Is(err, tools.ErrPermission) || readErr != nil || string(data) != "person" ||
				exists && (len(asked) != 2 || asked[0] == asked[1]) || !exists && len(asked) != 1 {
				t.Fatalf("exists=%v states=%v attempted=%v err=%v file=%q/%v", exists, asked, r.Attempted, err, data, readErr)
			}
		})
	}
}
