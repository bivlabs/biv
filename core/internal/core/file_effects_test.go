package core_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestOrdinaryFileEffectsKeepLargeUnrelatedSourcesOutOfTheObservation(t *testing.T) {
	for _, tool := range []string{"append_file", "edit_file", "write_file"} {
		t.Run(tool, func(t *testing.T) {
			input := request(t)
			input.Mode, input.AllowWrite = "work", true
			original := append(bytes.Repeat([]byte("unchanged repeated line\r\n"), 500), []byte("last line")...)
			target := filepath.Join(input.Workspace, "ideas.md")
			if err := os.WriteFile(target, original, 0600); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"cache-a", "cache-b"} {
				f, err := os.Create(filepath.Join(input.Workspace, name))
				if err != nil {
					t.Fatal(err)
				}
				if err := f.Truncate(40 << 20); err != nil {
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
			}
			want := append(bytes.Clone(original), []byte("\nPHONE_INTENT\n")...)
			args := map[string]any{"path": "ideas.md", "content": string(want)}
			switch tool {
			case "append_file":
				args["content"], args["expected_sha256"] = "\nPHONE_INTENT\n", fmt.Sprintf("%x", sha256.Sum256(original))
			case "edit_file":
				delete(args, "content")
				args["old"], args["new"] = "last line", "last line\nPHONE_INTENT\n"
			}
			encoded, err := json.Marshal(args)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				calls++
				if calls == 1 {
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "change", Name: tool, Arguments: encoded}}}, nil
				}
				if last := in.Messages[len(in.Messages)-1]; last.IsError {
					return provider.Turn{}, fmt.Errorf("native write failed: %s", last.Content)
				}
				return provider.Turn{Text: "The document was updated."}, nil
			}})
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			if final.State != core.Completed {
				t.Fatalf("ordinary document change failed: %+v", final)
			}
			got, err := os.ReadFile(target)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("original bytes were not preserved: bytes=%d err=%v", len(got), err)
			}
			_, events, _, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			var start, finish *core.Event
			for i := range events {
				event := &events[i]
				switch event.Kind {
				case "workspace_baseline":
					t.Fatal("ordinary file work captured a workspace baseline")
				case "file_write_started":
					if start != nil {
						t.Fatal("duplicate start")
					}
					start = event
				case "file_write_finished":
					if finish != nil {
						t.Fatal("duplicate finish")
					}
					finish = event
				}
			}
			if start == nil || finish == nil || start.File == nil || finish.File == nil ||
				start.File.Before == nil || finish.File.After == nil ||
				start.File.Path != "ideas.md" || start.File.ToolCallID != "change" ||
				start.File.Before.SHA256 != fmt.Sprintf("%x", sha256.Sum256(original)) ||
				finish.File.After.SHA256 != fmt.Sprintf("%x", sha256.Sum256(want)) ||
				finish.File.StartedSequence != start.Sequence || finish.File.Outcome != "applied" {
				t.Fatalf("missing actual before/after receipt: start=%+v finish=%+v", start, finish)
			}
			if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0600 {
				t.Fatalf("file mode changed: %v %v", info, err)
			}
			for _, name := range []string{"cache-a", "cache-b"} {
				data, err := os.ReadFile(filepath.Join(input.Workspace, name))
				if err != nil || len(data) != 40<<20 || bytes.Count(data, []byte{0}) != len(data) {
					t.Fatalf("unrelated cache %s changed: %v", name, err)
				}
			}
		})
	}
}
