package gate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestBatchReviewHoldNeedsDeclaredRootOrBatchReview(t *testing.T) {
	const class = "protected_file_batch"
	rows := []struct {
		name            string
		policy          Policy
		review, unbound bool
		held            bool
	}{
		{"declared unattended root, batch review on", declaredUnattendedRoot, true, false, true},
		{"declared unattended root, batch review off", declaredUnattendedRoot, false, false, true},
		{"undeclared unattended root, batch unbound", undeclaredUnattendedRoot, false, true, false},
		{"undeclared unattended root, batch review off", undeclaredUnattendedRoot, false, false, false},
	}
	if !ReviewableFileEffect("file_batch", class) {
		t.Fatal("file_batch is not a reviewable effect")
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			dir := t.TempDir()
			source := filepath.Join(dir, "source")
			if err := os.WriteFile(source, []byte("person"), 0600); err != nil {
				t.Fatal(err)
			}
			var probe holdProbe
			g := probe.bind(Gate{batchReview: row.review, batchUnbound: row.unbound, Ports: Ports{
				CheckGoal: func() error { return nil },
				Assess:    func(context.Context, provider.ToolCall) tools.Assessment { return tools.Assessment{} },
				PreToolUse: func(context.Context, provider.ToolCall) (hooks.Outcome, error) {
					return hooks.Outcome{Decision: hooks.Allow}, nil
				},
				Claim: func() (func(), error) { return func() {}, nil },
				Run:   func(context.Context, provider.ToolCall) (string, error) { return "", tools.ErrPermission },
			}})
			call := provider.ToolCall{ID: "move", Name: "file_batch", Arguments: []byte(`{"targets":[{"source":"source","destination":"dest"}]}`)}
			ex := tools.Executor{Workspace: dir, Policy: tools.Policy{Write: true}}
			r, err := g.InvokeFileBatch(t.Context(), row.policy, call, ex, nil, nil)
			probe.check(t, r, err, row.held, class)
			data, readErr := os.ReadFile(source)
			if _, destErr := os.Lstat(filepath.Join(dir, "dest")); readErr != nil || string(data) != "person" || !errors.Is(destErr, os.ErrNotExist) {
				t.Fatalf("source=%q/%v dest=%v", data, readErr, destErr)
			}
		})
	}
}
