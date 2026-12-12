package runtools_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

func TestApprovalPreviewPassesOnlyWellFormedSteps(t *testing.T) {
	var got [][]provider.ToolCall
	snap, err := runtools.BindApprovalPreview(registry.New[struct{}, tools.Assessment]().Snapshot(), func(_ context.Context, steps []provider.ToolCall) any {
		got = append(got, steps)
		return map[string]int{"steps": len(steps)}
	})
	if err != nil {
		t.Fatal(err)
	}
	bound, err := snap.Bind(struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	if op, err := bound.Resolve("preview_approvals"); err != nil || op.Effects != registry.Read || bound.WorkspaceGrant("preview_approvals") != registry.NoGrant {
		t.Fatalf("binding = %+v, %v", op, err)
	}
	call := func(args string) provider.ToolCall {
		return provider.ToolCall{ID: "call", Name: "preview_approvals", Arguments: json.RawMessage(args)}
	}
	tooMany := `{"steps":[` + strings.TrimSuffix(strings.Repeat(`{"tool":"read_file","arguments":{}},`, 21), ",") + `]}`
	for _, args := range []string{`{}`, `{"steps":[]}`, tooMany, `{"steps":[{"tool":"read_file","arguments":[]}]}`,
		`{"steps":[{"tool":"","arguments":{}}]}`, `{"steps":[{"tool":"read_file","arguments":{},"run":true}]}`, `{"steps":[{"tool":"read_file"}]}`} {
		if err := bound.Validate(call(args)); !errors.Is(err, tools.ErrArguments) {
			t.Fatalf("%s: %v", args, err)
		}
		if _, err := bound.Execute(t.Context(), call(args)); !errors.Is(err, tools.ErrArguments) {
			t.Fatalf("%s ran: %v", args, err)
		}
	}
	if len(got) != 0 {
		t.Fatalf("preview reached with bad steps: %v", got)
	}
	out, err := bound.Execute(t.Context(), call(`{"steps":[{"tool":"read_file","arguments":{"path":"a"}},{"tool":"run_command","arguments":{"argv":["ls"]}}]}`))
	if err != nil || out != `{"steps":2}` || len(got) != 1 {
		t.Fatalf("out = %s, %v, calls %d", out, err, len(got))
	}
	names := []string{got[0][0].Name, got[0][1].Name, got[0][0].ID, got[0][1].ID}
	if !slices.Equal(names, []string{"read_file", "run_command", "call.1", "call.2"}) || string(got[0][0].Arguments) != `{"path":"a"}` {
		t.Fatalf("steps = %+v", got[0])
	}
}
