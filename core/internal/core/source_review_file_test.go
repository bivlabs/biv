package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestReviewFileReaderUsesImmutableSnapshotAndRejectsOtherPaths(t *testing.T) {
	input := request(t)
	input.Prompt, input.MaxTurns = "Record the source.", 2
	input.Evidence = &evidence.Scope{Paths: []string{"."}}
	const original = "Reviewed text: \uc6d0\ubcf8 <&>\n"
	path := filepath.Join(input.Workspace, "answer.txt")
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	var review core.Event
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == input.Prompt {
			return provider.Turn{Text: "Source ready."}, nil
		}
		if len(in.Messages) == 1 {
			var calls []provider.ToolCall
			for _, item := range []struct{ id, path, field string }{
				{"original", "answer.txt", "review_file"},
				{"later", "created-later.txt", "review_file"},
				{"outside", "../outside.txt", "review_file"},
				{"wrong-field", "answer.txt", "message"},
			} {
				args, err := json.Marshal(map[string]any{"sequence": review.Sequence, "field": item.field, "path": item.path})
				if err != nil {
					return provider.Turn{}, err
				}
				calls = append(calls, provider.ToolCall{ID: item.id, Name: "read_run_event", Arguments: args})
			}
			return provider.Turn{ToolCalls: calls}, nil
		}
		seen := 0
		for _, message := range in.Messages {
			if message.Role != provider.ToolRole {
				continue
			}
			seen++
			if message.ToolCallID != "original" {
				if !message.IsError {
					return provider.Turn{}, fmt.Errorf("source file lookup widened access: %s", message.Content)
				}
				continue
			}
			var result core.SourceEventResult
			var file struct {
				Path   string `json:"path"`
				SHA256 string `json:"sha256"`
				Text   string `json:"text"`
			}
			raw, err := json.Marshal(review)
			if err != nil {
				return provider.Turn{}, err
			}
			if message.IsError || json.Unmarshal([]byte(message.Content), &result) != nil ||
				json.Unmarshal(result.Data, &file) != nil || file.Path != "answer.txt" ||
				file.Text != original || file.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(original))) ||
				result.SHA256 != fmt.Sprintf("%x", sha256.Sum256(raw)) {
				return provider.Turn{}, fmt.Errorf("reviewed original was not delivered as exact text: %s", message.Content)
			}
		}
		if seen != 4 {
			return provider.Turn{}, fmt.Errorf("source lookup results missing")
		}
		return provider.Turn{Text: "Verified the pinned file."}, nil
	}})
	source, err := engine.Submit(t.Context(), input)
	if err != nil || completed(t, engine, source.ID).State != core.Completed {
		t.Fatalf("source failed: %+v %v", source, err)
	}
	review, err = engine.Review(t.Context(), source.ID, core.ReviewRequest{RequestID: "review"})
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"answer.txt": "A newer live file.", "created-later.txt": "Not in the reviewed snapshot."} {
		if err := os.WriteFile(filepath.Join(input.Workspace, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	reader := input
	reader.RequestID, reader.Prompt = "reader", "Inspect the reviewed file."
	reader.Evidence = nil
	reader.SourceRunID, reader.SourceSequence = source.ID, review.Sequence
	run, err := engine.Submit(t.Context(), reader)
	if err != nil {
		t.Fatalf("pinned file read failed: %+v %v", run, err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("pinned file read failed: %+v", final)
	}
}
