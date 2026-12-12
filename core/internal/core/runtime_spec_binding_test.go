package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

func quarantineToolEngine(t *testing.T) *Engine {
	t.Helper()
	e := quarantineEngine(t)
	snapshot, err := newToolSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	e.toolSnapshot = snapshot
	return e
}

func testRunBinding(t *testing.T, e *Engine, run Run) boundRunTools {
	t.Helper()
	e.mu.Lock()
	j := e.runs[run.ID].journal
	e.mu.Unlock()
	r, executor := e.runExecutor(t.Context(), j, run, run.Request)
	b, err := r.bind(executor)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func SmokeRuntimeBindings(t *testing.T, e *Engine, base Run) {
	t.Helper()
	run := base
	run.Request = declarationRequest()
	run.Request.Workspace, run.Request.SourceRunID, run.Request.SourceSequence = base.Request.Workspace, base.ID, base.Sequence
	bound := testRunBinding(t, e, run)
	var input inputRef
	if err := e.visitInputs(t.Context(), base, nil, func(src inputSource, _ string) { input = src.Ref }); err != nil {
		t.Fatal(err)
	}
	inputArgs, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	for _, def := range bound.Definitions() {
		name := def.Name
		spec, _ := e.toolSnapshot.Lookup(name)
		if spec.Source.ID == "workspace" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			if spec.Source.Kind != registry.Builtin || spec.Item != protocol.ItemTool {
				t.Fatalf("wrong runtime source or item: %+v", spec)
			}
			op, err := bound.Resolve(name)
			if err != nil || op.WorkspaceClaim {
				t.Fatalf("wrong runtime binding for %s: %v", name, err)
			}
			if op.RequireGrant != nil {
				if err := op.RequireGrant(); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := op.Run(t.Context(), provider.ToolCall{Name: "other"}); !errors.Is(err, tools.ErrArguments) {
				t.Fatalf("name mismatch: %v", err)
			}
			call := provider.ToolCall{ID: "smoke", Name: name, Arguments: json.RawMessage(`{"unexpected":true}`)}
			success := true
			switch name {
			case "task_list":
				call.Arguments = json.RawMessage(`{}`)
			case "task_status":
				call.Arguments = json.RawMessage(fmt.Sprintf(`{"id":%q}`, base.ID))
			case "read_input":
				call.Arguments = inputArgs
			case "memory_update":
				call.Arguments = json.RawMessage(`{"scope":"workspace","id":"note","request_id":"smoke","expected_revision":0,"content":"smoke"}`)
			case "memory_search":
				call.Arguments = json.RawMessage(`{"scope":"workspace","query":"smoke"}`)
			case "conversation_search":
				call.Arguments = json.RawMessage(`{"query":"smoke"}`)
			case "read_run_event":
				call.Arguments = json.RawMessage(`{"sequence":1}`)
			default:
				success = false
			}
			got, err := bound.Execute(t.Context(), call)
			if (err == nil) != success {
				t.Fatalf("%s: %q, %v", name, got, err)
			}
		})
	}
}

func workspaceBinding(t *testing.T, e tools.Executor) *registry.Bound[tools.Assessment] {
	t.Helper()
	bound, err := tools.BindWorkspace(e)
	if err != nil {
		t.Fatal(err)
	}
	return bound
}
