package tools_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestRunningCommandReportsItsLatestOutputBeforeItsReceipt(t *testing.T) {
	var order []string
	var last string
	var total int64
	executor := tools.Executor{Workspace: t.TempDir(), Policy: tools.Policy{Exec: true}, OutputInterval: -1,
		CommandOutput: func(callID string, tail []byte, bytes int64) error {
			if callID != "c" {
				t.Errorf("output reported for %q", callID)
			}
			order = append(order, "output")
			last, total = string(tail), bytes
			return nil
		},
		CommandFinished: func(tools.CommandReceipt) error {
			order = append(order, "finished")
			return nil
		}}
	arguments, err := json.Marshal(map[string]any{"argv": []string{"/bin/sh", "-c", "printf 'first\\n'; printf 'second\\n' >&2"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tools.BoundWorkspaceForTest(t, executor).Execute(t.Context(), provider.ToolCall{ID: "c", Name: "run_command", Arguments: arguments}); err != nil {
		t.Fatal(err)
	}
	if last != "first\nsecond\n" || total != int64(len(last)) || len(order) < 2 || order[len(order)-1] != "finished" ||
		strings.Count(strings.Join(order, ","), "finished") != 1 {
		t.Fatalf("output %q of %d bytes, order %v", last, total, order)
	}
}
