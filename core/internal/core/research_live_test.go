//go:build research_live

package core_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestPublicResearchThroughCore(t *testing.T) {
	engine := budgetEngine(t, backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
		if len(input.Messages) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "public-source", Name: "read_source",
				Arguments: json.RawMessage(`{"url":"https://go.dev/robots.txt"}`)}}}, nil
		}
		return provider.Turn{Text: "The source-read attempt has ended; inspect its receipt."}, nil
	}})
	input := request(t)
	input.Mode, input.Research, input.Timeout = "plan", true, 30
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	var events []core.Event
	for {
		current, observed, changed, err := engine.Snapshot(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		if current.State != core.Running {
			if current.State != core.Completed {
				t.Fatalf("source fixture did not complete: %+v", current)
			}
			events = observed
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	reads := 0
	for _, event := range events {
		if event.SourceRead == nil {
			continue
		}
		reads++
		source := event.SourceRead
		if source.Error != "" || !source.Result.Complete || source.Result.Truncated ||
			source.Result.StatusCode != 200 || source.Result.Text == "" {
			t.Fatalf("public read was not verified: %+v", source)
		}
		t.Logf("PUBLIC_RESEARCH_OK url=%s status=%d bytes=%d sha256=%s",
			source.Result.FinalURL, source.Result.StatusCode, len(source.Result.Text), source.Result.SHA256)
	}
	if reads != 1 {
		t.Fatalf("source reads=%d", reads)
	}
}
