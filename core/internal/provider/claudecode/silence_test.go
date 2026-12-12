package claudecode_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
)

func TestASilentClaudeCodeRunEndsAsAStalledStream(t *testing.T) {
	c, _, _ := client(t, "stuck", func(config *claudecode.Config) { config.Silence = 200 * time.Millisecond })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err := c.Complete(ctx, provider.Input{RunID: "run-silent", Model: "sonnet",
		Messages: []provider.Message{{Role: provider.User, Content: "hi"}}}, nil)
	if !errors.Is(err, provider.ErrStreamIdle) || !errors.Is(err, provider.ErrIncompleteStream) || ctx.Err() != nil {
		t.Fatalf("a silent Claude Code run ended with %v", err)
	}
	if failure := provider.Classify(err); failure.Category != "incomplete_stream" || !failure.Retryable {
		t.Fatalf("a silent Claude Code run is classified %+v", failure)
	}
}
