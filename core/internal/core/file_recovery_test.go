package core_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestRetainedBaselineRestoresRepeatedDocumentWithoutReserializingIt(t *testing.T) {
	input := request(t)
	input.Mode, input.AllowWrite, input.MaxTurns = "work", true, 4
	input.Evidence = &evidence.Scope{Paths: []string{"notes.md"}}
	original := append(bytes.Repeat([]byte("history\r\n"), 1484), []byte("old ending")...)
	path := filepath.Join(input.Workspace, "notes.md")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var observedSource struct {
		RunID    core.RunID `json:"run_id"`
		Sequence uint64     `json:"sequence"`
		SHA256   string     `json:"sha256"`
	}
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		switch calls.Add(1) {
		case 1:
			offered := map[string]bool{}
			for _, tool := range in.Tools {
				offered[tool.Name] = true
			}
			if !offered["append_file"] || !offered["read_evidence_file"] {
				return provider.Turn{}, fmt.Errorf("native recovery tools were not offered")
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "bad-write", Name: "write_file",
				Arguments: json.RawMessage(`{"path":"notes.md","content":"lost\u0000"}`)}}}, nil
		case 2:
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "original", Name: "read_evidence_file",
				Arguments: json.RawMessage(`{"path":"notes.md"}`)}}}, nil
		case 3:
			var snapshot struct {
				Data    []byte          `json:"data_base64"`
				Source  json.RawMessage `json:"source_ref"`
				Current struct {
					Exists bool   `json:"exists"`
					SHA256 string `json:"sha256"`
				} `json:"current_target"`
			}
			last := in.Messages[len(in.Messages)-1]
			if last.IsError || json.Unmarshal([]byte(last.Content), &snapshot) != nil ||
				!bytes.Equal(snapshot.Data, original) || !snapshot.Current.Exists ||
				snapshot.Current.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte("lost\x00"))) {
				return provider.Turn{}, fmt.Errorf("fixed original or current raw hash was lost")
			}
			if err := json.Unmarshal(snapshot.Source, &observedSource); err != nil {
				return provider.Turn{}, err
			}
			args, err := json.Marshal(map[string]any{"path": "notes.md", "content": "\nNew note.\n",
				"expected_sha256": snapshot.Current.SHA256, "restore_baseline": true})
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "restore-append", Name: "append_file", Arguments: args}}}, err
		case 4:
			last := in.Messages[len(in.Messages)-1]
			if last.IsError {
				return provider.Turn{}, fmt.Errorf("native recovery failed: %s", last.Content)
			}
			return provider.Turn{Text: "The original bytes were restored and one note was appended."}, nil
		default:
			return provider.Turn{}, fmt.Errorf("unexpected recovery replay")
		}
	}})
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("native recovery did not finish: %s %s", final.State, final.Error)
	}
	want := append(bytes.Clone(original), []byte("\nNew note.\n")...)
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, want) {
		t.Fatalf("the original repeated prefix was not restored exactly: %d bytes %v", len(data), err)
	}
	baseline := runEvent(t, engine, run.ID, func(event core.Event) bool { return event.Kind == "workspace_baseline" })
	if observedSource.RunID != run.ID || observedSource.Sequence != baseline.Sequence ||
		observedSource.SHA256 != fmt.Sprintf("%x", sha256.Sum256(original)) {
		t.Fatalf("recovery substituted its live file or reader event for the source: %+v", observedSource)
	}
}

func TestAppendIsCountedAsAWriteWhenTheRunStops(t *testing.T) {
	input := request(t)
	input.Mode, input.AllowWrite, input.MaxTurns = "work", true, 1
	path := filepath.Join(input.Workspace, "notes.md")
	if err := os.WriteFile(path, []byte("before\n"), 0600); err != nil {
		t.Fatal(err)
	}
	args, err := json.Marshal(map[string]string{"path": "notes.md", "content": "after\n",
		"expected_sha256": fmt.Sprintf("%x", sha256.Sum256([]byte("before\n")))})
	if err != nil {
		t.Fatal(err)
	}
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "append", Name: "append_file", Arguments: args}}}, nil
	}})
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, run.ID)
	if final.State != core.Failed || final.Failure == nil || final.Failure.Effects.Writes != 1 || final.Failure.RetrySafe {
		t.Fatalf("stopped append was treated as effect-free: %+v", final)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "before\nafter\n" {
		t.Fatalf("append did not run exactly once: %q %v", data, err)
	}
}
