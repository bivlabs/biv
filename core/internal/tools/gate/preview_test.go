package gate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

func previewGate(t *testing.T, acted *[]string) (Gate, string) {
	t.Helper()
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "kept.txt"), []byte("person's file"), 0o600); err != nil {
		t.Fatal(err)
	}
	ex := tools.Executor{Workspace: workspace, Policy: tools.Policy{Write: true, Exec: true}}
	b := workspaceBinding(t, ex)
	act := func(name string) { *acted = append(*acted, name) }
	remove := tools.Action{Class: "delete_recursive", Summary: "Delete build", Targets: []tools.ActionTarget{{Kind: "path", Value: "build"}}}
	g := Gate{Ports: Ports{
		Validate: b.Validate, WorkspaceGrant: b.WorkspaceGrant, CheckGoal: func() error { return nil }, Replacement: ex.PrepareReplacement,
		Assess: func(_ context.Context, c provider.ToolCall) tools.Assessment {
			if c.Name == "run_command" {
				return tools.Assessment{Actions: []tools.Action{remove}}
			}
			return tools.Assessment{}
		},
		PreToolUse: func(context.Context, provider.ToolCall) (hooks.Outcome, error) {
			act("pre_tool_use")
			return hooks.Outcome{}, nil
		},
		PermissionRequest: func(context.Context, provider.ToolCall) (hooks.Outcome, error) {
			act("permission_request")
			return hooks.Outcome{}, nil
		},
		PostToolUse: func(context.Context, provider.ToolCall, string, error) (hooks.Outcome, error) {
			act("post_tool_use")
			return hooks.Outcome{}, nil
		},
		ConfirmWork: func(context.Context, provider.ToolCall, registry.Grant) error { act("confirm_work"); return nil },
		ResolveTarget: func(ctx context.Context, _ provider.ToolCall) (context.Context, tools.Assessment, error) {
			act("resolve_target")
			return ctx, tools.Assessment{}, nil
		},
		RecordActions: func([]tools.Action, string, string) error { act("record"); return nil },
		AwaitApproval: func(context.Context, provider.ToolCall, *tools.Danger) error { act("await"); return nil },
		CheckRules:    func(context.Context, provider.ToolCall, registry.Grant) error { act("rules"); return nil },
		Claim:         func() (func(), error) { act("claim"); return func() {}, nil },
		PrepareCommand: func(ctx context.Context, c provider.ToolCall) (context.Context, provider.ToolCall, error) {
			act("prepare_command")
			return ctx, c, nil
		},
		Run: func(context.Context, provider.ToolCall) (string, error) { act("run"); return "", nil },
	}}
	g.Pre = func(raw json.RawMessage) json.RawMessage { act("pre"); return raw }
	g.Post = func(provider.ToolCall, string, error) { act("post") }
	return g.ForLoop(true, workspace), workspace
}

func previewCall(name, args string) provider.ToolCall {
	return provider.ToolCall{ID: "step", Name: name, Arguments: json.RawMessage(args)}
}

func previewNotOffered(name string) string {
	switch name {
	case "launch_rocket":
		return "unknown_tool"
	case "list_files":
		return "not_offered"
	}
	return ""
}

func TestPreviewHandlesEachStepByTheRules(t *testing.T) {
	guarded := Policy{ApprovalPolicy: "guarded", AllowWrite: true, AllowExec: true}
	remove := previewCall("run_command", `{"argv":["rm","-rf","build"]}`)
	for _, tc := range []struct {
		name             string
		policy           Policy
		call             provider.ToolCall
		handling, reason string
		targets          []tools.ActionTarget
	}{
		{"trusted read runs", guarded, previewCall("read_file", `{"path":"kept.txt"}`), PreviewRuns, "", nil},
		{"new file runs", guarded, previewCall("write_file", `{"path":"new.txt","content":"x"}`), PreviewRuns, "", nil},
		{"novel danger asks", guarded, remove, PreviewAsks, "delete_recursive", []tools.ActionTarget{{Kind: "path", Value: "build"}}},
		{"replacing a person's file asks", guarded, previewCall("write_file", `{"path":"kept.txt","content":"x"}`), PreviewAsks, tools.ReplaceFileClass, []tools.ActionTarget{{Kind: "path", Value: "kept.txt"}}},
		{"strictest mode write asks", Policy{ApprovalPolicy: "ask", AllowWrite: true}, previewCall("write_file", `{"path":"new.txt","content":"x"}`), PreviewAsks, "every_change", nil},
		{"unattended danger refused", Policy{ApprovalPolicy: "guarded", AllowExec: true, Unattended: true}, remove, PreviewRefused, "needs_owner", []tools.ActionTarget{{Kind: "path", Value: "build"}}},
		{"missing grant refused", Policy{ApprovalPolicy: "guarded"}, previewCall("write_file", `{"path":"new.txt","content":"x"}`), PreviewRefused, "not_granted", nil},
		{"unknown tool refused", guarded, previewCall("launch_rocket", `{}`), PreviewRefused, "unknown_tool", nil},
		{"masked tool refused", guarded, previewCall("list_files", `{"path":"."}`), PreviewRefused, "not_offered", nil},
		{"malformed refused", guarded, provider.ToolCall{Name: "read_file", Arguments: json.RawMessage(`{`)}, PreviewRefused, "invalid_arguments", nil},
		{"live screen target at run", guarded, previewCall("computer_act", `{}`), PreviewAtRun, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var acted []string
			g, workspace := previewGate(t, &acted)
			got := Preview(t.Context(), g, func(string) Policy { return tc.policy }, previewNotOffered, []provider.ToolCall{tc.call})
			step := got.Steps[0]
			if step.Handling != tc.handling || step.Reason != tc.reason || !slices.Equal(step.Targets, tc.targets) {
				t.Fatalf("step = %+v; want %s %s %v", step, tc.handling, tc.reason, tc.targets)
			}
			if len(acted) != 0 || !got.NothingRan || !got.Hooks {
				t.Fatalf("acted = %v, nothing_ran %v, hooks %v", acted, got.NothingRan, got.Hooks)
			}
			if data, err := os.ReadFile(filepath.Join(workspace, "kept.txt")); err != nil || string(data) != "person's file" {
				t.Fatalf("kept.txt = %q, %v", data, err)
			}
			if _, err := os.Stat(filepath.Join(workspace, "new.txt")); !os.IsNotExist(err) {
				t.Fatalf("new.txt exists: %v", err)
			}
		})
	}
}

func TestPreviewNamesTheStepsThatAskAndThoseRefused(t *testing.T) {
	var acted []string
	g, _ := previewGate(t, &acted)
	g.Ports.PreToolUse, g.Ports.PermissionRequest = nil, nil
	steps := []provider.ToolCall{
		previewCall("read_file", `{"path":"kept.txt"}`),
		previewCall("run_command", `{"argv":["rm","-rf","build"]}`),
		previewCall("write_file", `{"path":"kept.txt","content":"x"}`),
		previewCall("launch_rocket", `{}`),
	}
	got := Preview(t.Context(), g, func(string) Policy { return Policy{ApprovalPolicy: "guarded", AllowWrite: true, AllowExec: true} }, previewNotOffered, steps)
	if !slices.Equal(got.Asks, []int{2, 3}) || !slices.Equal(got.Refused, []int{4}) || got.Hooks || !got.NothingRan || len(acted) != 0 {
		t.Fatalf("answer = %+v, acted %v", got, acted)
	}
	for i, step := range got.Steps {
		if step.Step != i+1 || step.Tool != steps[i].Name {
			t.Fatalf("step %d = %+v", i, step)
		}
	}
}
