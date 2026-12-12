package tools_test

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

func TestGateWorkspaceGrantSet(t *testing.T) {
	snap := workspaceSnapshot(t)
	all, err := snap.Bind(tools.Executor{Policy: tools.Policy{Exec: true, Write: true}, Processes: new(processes.Manager)})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]registry.Grant{
		"write_file": registry.WriteGrant, "edit_file": registry.WriteGrant, "append_file": registry.WriteGrant,
		"run_command": registry.ExecGrant, "process_start": registry.ExecGrant,
		"process_input": registry.ExecGrant, "process_cancel": registry.ExecGrant,
	}
	for _, policy := range []tools.Policy{{}, {Write: true}, {Exec: true}, {Write: true, Exec: true}} {
		b, err := snap.Bind(tools.Executor{Policy: policy})
		if err != nil {
			t.Fatal(err)
		}
		got := make(map[string]registry.Grant)
		for _, def := range all.Definitions() {
			if grant := b.WorkspaceGrant(def.Name); grant != registry.NoGrant {
				got[def.Name] = grant
			}
		}
		if !maps.Equal(got, want) {
			t.Fatalf("policy %+v: claims %v, want %v", policy, got, want)
		}
	}
}

func workspaceSnapshot(t *testing.T) registry.Snapshot[tools.Executor, tools.Assessment] {
	t.Helper()
	r := registry.New[tools.Executor, tools.Assessment]()
	specs := tools.WorkspaceSpecs(func(e tools.Executor) tools.Executor { return e })
	if err := r.Register(tools.Executor{}, specs...); err != nil {
		t.Fatal(err)
	}
	return r.Snapshot()
}

func TestWorkspaceBindingPolicy(t *testing.T) {
	snap := workspaceSnapshot(t)
	for _, tc := range []struct {
		names   string
		effects registry.Effects
		claim   bool
		grant   string
	}{
		{"read_file list_files search route_map", registry.Read, false, ""},
		{"write_file append_file edit_file", registry.Write, true, "write"},
		{"run_command", 0, true, "exec"},
		{"resolve_command", 0, false, "exec"},
		{"process_start process_input process_cancel", 0, true, "process"},
		{"process_read process_wait", registry.Read, false, "process"},
	} {
		for _, name := range strings.Fields(tc.names) {
			spec, ok := snap.Lookup(name)
			if !ok || spec.Source.Kind != registry.Builtin || spec.Item != protocol.ItemTool ||
				spec.Effects != tc.effects || spec.Opaque != (tc.effects == 0) {
				t.Fatalf("%s: wrong declaration %+v", name, spec)
			}
			for _, e := range []tools.Executor{{}, {Policy: tools.Policy{Write: true}},
				{Policy: tools.Policy{Exec: true}}, {Policy: tools.Policy{Exec: true}, Processes: new(processes.Manager)}} {
				want := tc.grant == "" || tc.grant == "write" && e.Policy.Write || tc.grant == "exec" && e.Policy.Exec ||
					tc.grant == "process" && e.Policy.Exec && e.Processes != nil
				op, offered := spec.Factory(e)
				if offered != want || op.WorkspaceClaim != tc.claim || (op.RequireGrant == nil) != (tc.grant == "") {
					t.Fatalf("%s: offer=%t claim=%t requireGrant=%t", name, offered, op.WorkspaceClaim, op.RequireGrant != nil)
				}
				if op.RequireGrant != nil {
					err := op.RequireGrant()
					if want && err != nil || !want && !errors.Is(err, tools.ErrPermission) {
						t.Fatalf("%s: grant returned %v", name, err)
					}
				}
				if !offered {
					if _, err := op.Run(t.Context(), provider.ToolCall{Name: name}); !errors.Is(err, tools.ErrPermission) {
						t.Fatalf("%s: unavailable handler returned %v", name, err)
					}
				}
			}
		}
	}
}
