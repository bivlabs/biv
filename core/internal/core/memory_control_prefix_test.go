package core_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestMemoryControlCompactionPreservesTheOriginalPrefixAndPinnedIntent(t *testing.T) {
	for _, test := range []struct {
		mode   memory.ControlMode
		legacy bool
	}{
		{memory.MemoryOff, false}, {memory.MemoryOff, true}, {memory.RecallOnly, false},
	} {
		t.Run(fmt.Sprintf("%s-legacy-%t", test.mode, test.legacy), func(t *testing.T) {
			var old, compacted provider.Input
			calls, summaries := 0, 0
			adapter := compactBackend{backend: backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
				calls++
				if calls == 1 {
					old = input
				}
				return provider.Turn{Text: "done"}, nil
			}}, compact: func(_ context.Context, input provider.Input) (provider.Compacted, error) {
				summaries++
				compacted = input
				return provider.Compacted{Messages: []provider.Message{{Role: provider.Assistant, Content: "A summary of the actual work."}}}, nil
			}}
			config := core.Config{Directory: t.TempDir(), Credentials: credentials{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
			engine, err := newTestEngine(t, t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if engine != nil {
					if err := engine.Close(); err != nil {
						t.Error(err)
					}
				}
			})
			input := request(t)
			input.MemoryScope, input.Instructions = "workspace", "original opaque instructions"
			if err := os.WriteFile(filepath.Join(input.Workspace, "AGENTS.md"), []byte("old workspace instructions"), 0600); err != nil {
				t.Fatal(err)
			}
			intent, err := engine.Intents.Apply(t.Context(), intents.Change{ID: "pinned", RequestID: "intent", Workspace: input.Workspace,
				Document: json.RawMessage(`{"version":1,"original":{"text":"Original pinned purpose"},"caller":{"kind":"human"}}`)})
			if err != nil {
				t.Fatal(err)
			}
			pin := intent.Reference()
			input.Intent = &pin
			if _, err := engine.UpdateMemory(t.Context(), memory.Change{Key: memory.Key{Scope: "workspace", Workspace: input.Workspace, ID: "private"},
				RequestID: "private", Content: "automatic-private-memory"}); err != nil {
				t.Fatal(err)
			}
			first, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			completed(t, engine, first.ID)
			setMemoryMode(t, engine, first, test.mode)
			if err := engine.Close(); err != nil {
				t.Fatal(err)
			}
			engine = nil
			if test.legacy {
				path := filepath.Join(config.Directory, "runs", string(first.ID)+".jsonl")
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var rewritten bytes.Buffer
				for _, line := range bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n")) {
					var fields map[string]json.RawMessage
					if err := json.Unmarshal(line, &fields); err != nil {
						t.Fatal(err)
					}
					if rawPrefix, ok := fields["prefix"]; ok {
						var prefix core.ContextPrefix
						if err := json.Unmarshal(rawPrefix, &prefix); err != nil {
							t.Fatal(err)
						}
						prefix.Memory = nil
						fields["prefix"], err = json.Marshal(prefix)
						if err != nil {
							t.Fatal(err)
						}
					}
					encoded, err := json.Marshal(fields)
					if err != nil {
						t.Fatal(err)
					}
					rewritten.Write(encoded)
					rewritten.WriteByte('\n')
				}
				if err := os.WriteFile(path, rewritten.Bytes(), 0600); err != nil {
					t.Fatal(err)
				}
			}
			engine, err = newTestEngine(t, t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := engine.Intents.Apply(t.Context(), intents.Change{ID: "pinned", RequestID: "intent-later", ExpectedRevision: intent.Revision,
				Workspace: input.Workspace, Document: json.RawMessage(`{"version":1,"original":{"text":"Original pinned purpose"},"caller":{"kind":"human"},"definition":{"objective":"A later unadmitted purpose","scope":[],"exclusions":[],"constraints":[],"criteria":[{"id":"later","text":"A later unadmitted criterion"}]}}`)}); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(input.Workspace, "AGENTS.md"), []byte("new workspace instructions"), 0600); err != nil {
				t.Fatal(err)
			}
			input.RequestID, input.SessionID, input.Prompt = "continue-prefix", first.SessionID, "new task"
			input.Instructions, input.AllowWrite, input.Compact = "new opaque instructions", true, true
			next, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, next.ID); final.State != core.Completed || calls != 2 || summaries != 1 {
				t.Fatalf("normal compaction failed or added a call: %s calls=%d summaries=%d", final.Error, calls, summaries)
			}
			if !strings.Contains(compacted.System, "original opaque instructions") || !strings.Contains(compacted.System, "Original pinned purpose") ||
				strings.Contains(compacted.System, "new opaque instructions") || strings.Contains(compacted.System, "new workspace instructions") ||
				strings.Contains(compacted.System, "A later unadmitted purpose") {
				t.Fatalf("compaction changed original instructions/intent:\n%s", compacted.System)
			}
			if test.mode == memory.RecallOnly {
				if compacted.System != old.System || !reflect.DeepEqual(compacted.Tools, old.Tools) {
					t.Fatal("recall-only changed the original prefix")
				}
			} else {
				if strings.Contains(compacted.System, "automatic-private-memory") {
					t.Fatal("off leaked the old automatic reference")
				}
				if strings.Contains(compacted.System, "old workspace instructions") == test.legacy {
					t.Fatal("legacy/proven auxiliary context treatment differs")
				}
				for _, tool := range compacted.Tools {
					if tool.Name == "write_file" || strings.HasPrefix(tool.Name, "memory_") {
						t.Fatalf("compaction widened its old tool ceiling: %s", tool.Name)
					}
				}
			}
			start := runEvent(t, engine, next.ID, func(e core.Event) bool { return e.Kind == "compaction_started" })
			if start.ModelRequest == nil || start.ModelRequest.SystemSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(compacted.System))) {
				t.Fatal("compaction observation does not match the actual original prefix")
			}
		})
	}
}
