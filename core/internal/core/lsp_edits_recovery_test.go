package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestLSPEditReceiptsSurviveRestartWithoutReplayingWrites(t *testing.T) {
	for _, lostFinish := range []bool{false, true} {
		name := "finished"
		if lostFinish {
			name = "attempt-only"
		}
		t.Run(name, func(t *testing.T) {
			config := core.Config{Directory: t.TempDir(), Credentials: credentials{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(context.Context, provider.Input) (provider.Turn, error) {
					return provider.Turn{Text: "done"}, nil
				}}}}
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
			input.AllowWrite = true
			path := filepath.Join(input.Workspace, "main.go")
			if err := os.WriteFile(path, []byte(lspEditBefore), 0600); err != nil {
				t.Fatal(err)
			}
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			completed(t, engine, run.ID)
			server := editServer(t, engine, input.Workspace)
			query := core.LSPEditRequest{RequestID: "preview", ServerID: server.ID,
				Query: lsp.QueryRequest{Method: "rename", Path: "main.go", Line: 1, Character: 4, NewName: "renamed"}}
			preview, err := engine.ReviewLSPEdit(t.Context(), run.ID, query)
			if err != nil {
				t.Fatal(err)
			}
			decision := editDecision(preview, "apply-once", "approve")
			if _, err := engine.DecideLSPEdit(t.Context(), run.ID, decision); err != nil {
				t.Fatal(err)
			}
			if err := engine.Close(); err != nil {
				t.Fatal(err)
			}
			engine = nil
			journalPath := filepath.Join(config.Directory, "runs", string(run.ID)+".jsonl")
			data, err := os.ReadFile(journalPath)
			if err != nil {
				t.Fatal(err)
			}
			var kept []byte
			wantKind, wantState := "lsp_edit_finished", "applied"
			if lostFinish {
				wantKind, wantState = "lsp_edit_started", "attempted"
			}
			found := false
			for _, line := range bytes.SplitAfter(data, []byte("\n")) {
				if len(bytes.TrimSpace(line)) == 0 {
					continue
				}
				var event core.Event
				if err := json.Unmarshal(line, &event); err != nil {
					t.Fatal(err)
				}
				if event.Kind == wantKind {
					line = append(append([]byte(nil), bytes.TrimSuffix(line, []byte("}\n"))...),
						[]byte(`,"future":{"integer":9007199254740993123}}`+"\n")...)
					found = true
				}
				kept = append(kept, line...)
				if lostFinish && found {
					break
				}
			}
			if !found {
				t.Fatal("missing effect receipt")
			}
			if err := os.WriteFile(journalPath, kept, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("external work after crash\n"), 0600); err != nil {
				t.Fatal(err)
			}
			engine, err = newTestEngine(t, t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := engine.DecideLSPEdit(t.Context(), run.ID, decision)
			if err != nil || receipt.Kind != wantKind || receipt.LSPEditReceipt == nil ||
				receipt.LSPEditReceipt.State != wantState {
				t.Fatalf("recovered receipt = %+v, %v", receipt, err)
			}
			raw, err := json.Marshal(receipt)
			if err != nil || !strings.Contains(string(raw), `"future":{"integer":9007199254740993123}`) {
				t.Fatal("recovery lost original unknown receipt fields")
			}
			retried, err := engine.ReviewLSPEdit(t.Context(), run.ID, query)
			if err != nil || retried.Sequence != preview.Sequence {
				t.Fatal("stored review required a restarted language server")
			}
			decision.RequestID = "another-apply"
			if _, err := engine.DecideLSPEdit(t.Context(), run.ID, decision); !errors.Is(err, core.ErrConflict) {
				t.Fatalf("new decision replayed the old candidate: %v", err)
			}
			data, err = os.ReadFile(path)
			if err != nil || string(data) != "external work after crash\n" {
				t.Fatal("receipt inspection or restart replayed a workspace effect")
			}
		})
	}
}
