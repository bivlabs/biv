package core_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestReadReuseRevalidatesBytesPreservesOriginsAndHonorsSourceCut(t *testing.T) {
	startPDFReader(t)
	var original core.Run
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		prompt := in.Messages[0].Content
		if prompt == "seed" {
			if len(in.Messages) == 1 {
				return provider.Turn{ToolCalls: []provider.ToolCall{
					{ID: "steady", Name: "read_file", Arguments: json.RawMessage(`{"path":"steady.txt"}`)},
					{ID: "changed", Name: "read_file", Arguments: json.RawMessage(`{"path":"changed.txt"}`)},
					{ID: "removed", Name: "read_file", Arguments: json.RawMessage(`{"path":"removed.txt"}`)},
					{ID: "document", Name: "read_file", Arguments: json.RawMessage(`{"path":"paper.pdf"}`)},
					{ID: "page", Name: "read_file", Arguments: json.RawMessage(`{"path":"paper.pdf","pages":"1","images":true}`)},
					{ID: "notes", Name: "read_file", Arguments: json.RawMessage(`{"path":"notes.pdf"}`)},
					{ID: "part", Name: "read_file", Arguments: json.RawMessage(`{"path":"part.txt","offset_bytes":0,"limit_bytes":4}`)},
					{ID: "photo", Name: "read_file", Arguments: json.RawMessage(`{"path":"photo.png"}`)},
				}}, nil
			}
			return provider.Turn{Text: "Original files inspected."}, nil
		}
		_, raw, found := strings.Cut(in.System, core.ReadReuseHeader)
		var projection core.ReadReuse
		if !found || json.NewDecoder(strings.NewReader(raw)).Decode(&projection) != nil {
			return provider.Turn{}, fmt.Errorf("revalidated reads did not reach actual provider input")
		}
		want := 4
		if prompt == "prefix" || prompt == "changed" {
			want = 1
		}
		if len(projection.Files) != want {
			return provider.Turn{}, fmt.Errorf("%s: wrong reused files: %+v", prompt, projection)
		}
		for _, skipped := range projection.Excluded {
			if skipped.Path == "paper.pdf" || skipped.Path == "photo.png" || skipped.Path == "part.txt" {
				return provider.Turn{}, fmt.Errorf("%s: a partial or picture read was judged against its file: %+v", prompt, projection)
			}
		}
		for _, file := range projection.Files {
			if file.Path == "paper.pdf" || file.Path == "photo.png" || file.Path == "part.txt" {
				return provider.Turn{}, fmt.Errorf("%s: a partial or picture read was reused: %+v", prompt, projection)
			}
			if file.SourceRunID != original.ID || file.SourceSequence == 0 ||
				file.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(file.Content))) {
				return provider.Turn{}, fmt.Errorf("original read source was replaced")
			}
			if prompt == "changed" && file.Path != "steady.txt" {
				return provider.Turn{}, fmt.Errorf("changed or removed content was reused")
			}
		}
		if prompt == "changed" {
			reasons := map[string]string{}
			for _, skipped := range projection.Excluded {
				reasons[skipped.Path] = skipped.Reason
			}
			if reasons["changed.txt"] != "changed" || reasons["removed.txt"] != "unavailable" || reasons["notes.pdf"] != "changed" {
				return provider.Turn{}, fmt.Errorf("stale read exclusions missing: %+v", projection)
			}
		}
		return provider.Turn{Text: "Used the revalidated original observations."}, nil
	}}
	engine := budgetEngine(t, adapter)
	input := request(t)
	input.Prompt, input.MaxTurns = "seed", 2
	for _, name := range []string{"steady.txt", "changed.txt", "removed.txt", "part.txt"} {
		if err := os.WriteFile(filepath.Join(input.Workspace, name), []byte("original "+name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(input.Workspace, "paper.pdf"), pdfPages("original paper"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(input.Workspace, "notes.pdf"), pdfPages("original notes"), 0600); err != nil {
		t.Fatal(err)
	}
	var photo bytes.Buffer
	if err := png.Encode(&photo, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(input.Workspace, "photo.png"), photo.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	var err error
	original, err = engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	original = completed(t, engine, original.ID)
	if original.State != core.Completed {
		t.Fatal(original)
	}
	steady := runEvent(t, engine, original.ID, func(e core.Event) bool {
		return e.Message != nil && e.Message.Role == provider.ToolRole && e.Message.ToolCallID == "steady"
	})
	input.SourceRunID, input.SourceSequence, input.ReuseReads, input.MaxTurns = original.ID, original.Sequence, true, 1
	var reused core.Run
	for _, scenario := range []string{"reuse", "chain", "prefix", "changed"} {
		input.RequestID, input.Prompt = scenario, scenario
		input.SourceRunID, input.SourceSequence = original.ID, original.Sequence
		switch scenario {
		case "chain":
			input.SourceRunID, input.SourceSequence = reused.ID, reused.Sequence
		case "prefix":
			input.SourceSequence = steady.Sequence
		case "changed":
			if err := os.WriteFile(filepath.Join(input.Workspace, "changed.txt"), []byte("new contents"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(input.Workspace, "removed.txt")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(input.Workspace, "notes.pdf"), pdfPages("revised notes"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		run, err := engine.Submit(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		final := completed(t, engine, run.ID)
		if final.State != core.Completed {
			t.Fatal(final)
		}
		if scenario == "reuse" {
			reused = final
		}
		event := runEvent(t, engine, run.ID, func(e core.Event) bool { return e.ReadReuse != nil })
		if event.ReadReuse.SourceRunID != input.SourceRunID || event.ReadReuse.SourceSequence != input.SourceSequence {
			t.Fatal("read reuse did not retain the selected prefix")
		}
	}
	input.RequestID, input.Workspace = "foreign", t.TempDir()
	if _, err := engine.Submit(t.Context(), input); err == nil {
		t.Fatal("read reuse crossed workspaces")
	}
	input.SourceRunID, input.SourceSequence = "", 0
	if _, err := core.ParseRequest(input); err == nil {
		t.Fatal("read reuse accepted an unbound source")
	}
}
