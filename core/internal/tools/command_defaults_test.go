package tools_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestCommandTimeoutIsOptionalAndBoundedByTheCommandMaximum(t *testing.T) {
	executor := tools.Executor{Workspace: t.TempDir(), Policy: tools.Policy{Exec: true}}
	run := func(arguments string) error {
		_, err := tools.BoundWorkspaceForTest(t, executor).Execute(t.Context(), provider.ToolCall{Name: "run_command", Arguments: json.RawMessage(arguments)})
		return err
	}
	if err := run(`{"argv":["/bin/sh","-c","exit 0"]}`); err != nil {
		t.Fatalf("a command without timeout_seconds was refused: %v", err)
	}
	if err := run(fmt.Sprintf(`{"argv":["/bin/sh","-c","exit 0"],"timeout_seconds":%d}`, tools.MaxCommandTimeout)); err != nil {
		t.Fatalf("the largest command timeout was refused: %v", err)
	}
	for _, timeout := range []int{tools.MaxCommandTimeout + 1, -1} {
		err := run(fmt.Sprintf(`{"argv":["/bin/sh","-c","exit 0"],"timeout_seconds":%d}`, timeout))
		if !errors.Is(err, tools.ErrArguments) {
			t.Fatalf("timeout %d: %v, want an argument error", timeout, err)
		}
	}
	var schema struct {
		Properties map[string]struct {
			Maximum int `json:"maximum"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	for _, definition := range tools.BoundWorkspaceForTest(t, executor).Definitions() {
		if definition.Name == "run_command" {
			if err := json.Unmarshal(definition.Parameters, &schema); err != nil {
				t.Fatal(err)
			}
		}
	}
	if slices.Contains(schema.Required, "timeout_seconds") || schema.Properties["timeout_seconds"].Maximum != tools.MaxCommandTimeout {
		t.Fatalf("run_command schema requires or caps the timeout differently: %+v", schema)
	}
}
