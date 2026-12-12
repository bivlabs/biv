//go:build lsp_live

package core_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestLSPEditRealRenameUpdatesCrossFileCompletionWithoutExtraSync(t *testing.T) {
	executable, err := exec.LookPath("gopls")
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{"GOPROXY": "off", "GOSUMDB": "off", "GOWORK": "off", "GOTOOLCHAIN": "local"} {
		t.Setenv(key, value)
	}
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	input.AllowWrite = true
	for name, text := range map[string]string{
		"go.mod":      "module example.test/lsp-edit-overlay\n\ngo 1.26.0\n",
		"main.go":     "package sample\n\nvar OldName = 1\n",
		"other.go":    "package sample\n\nfunc Other() int { return OldName }\n",
		"complete.go": "package sample\n\nvar Completed = 0\n",
	} {
		if err := os.WriteFile(filepath.Join(input.Workspace, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, run.ID)
	server, err := engine.LSP.Start(t.Context(), lsp.StartRequest{RequestID: "live-rename", Workspace: input.Workspace,
		LanguageID: "go", Argv: []string{executable, "serve"}})
	if err != nil {
		t.Fatal(err)
	}
	rename, err := engine.ReviewLSPEdit(t.Context(), run.ID, core.LSPEditRequest{RequestID: "rename", ServerID: server.ID,
		Query: lsp.QueryRequest{Method: "rename", Path: "main.go", Line: 2, Character: 4, NewName: "NewName", Documents: []string{"other.go"}}})
	if err != nil || rename.LSPEditReview == nil || len(rename.LSPEditReview.Reply.Result.Candidates) != 1 ||
		!rename.LSPEditReview.Reply.Result.Candidates[0].Available || len(rename.LSPEditReview.Reply.Result.Candidates[0].Files) != 2 {
		t.Fatalf("real rename preview: %+v, %v", rename, err)
	}
	applied, err := engine.DecideLSPEdit(t.Context(), run.ID, editDecision(rename, "rename-decision", "approve"))
	if err != nil || applied.LSPEditReceipt.State != "applied" || applied.LSPEditReceipt.SynchronizationError != "" {
		t.Fatalf("real rename apply: %+v, %v", applied, err)
	}
	path := filepath.Join(input.Workspace, "complete.go")
	if err := os.WriteFile(path, []byte("package sample\n\nvar Completed = NewN\n"), 0600); err != nil {
		t.Fatal(err)
	}
	completion, err := engine.ReviewLSPEdit(t.Context(), run.ID, core.LSPEditRequest{RequestID: "completion", ServerID: server.ID,
		Query: lsp.QueryRequest{Method: "completion", Path: "complete.go", Line: 2, Character: 20}})
	if err != nil || completion.LSPEditReview == nil {
		t.Fatalf("real completion: %+v, %v", completion, err)
	}
	found := -1
	for i, candidate := range completion.LSPEditReview.Reply.Result.Candidates {
		if candidate.Title == "NewName" && candidate.Available {
			found = i
			break
		}
	}
	if found < 0 {
		t.Fatalf("renamed symbol missing without manual resync: %s", completion.LSPEditReview.Reply.Result.Payload)
	}
	candidate := completion.LSPEditReview.Reply.Result.Candidates[found]
	decision := core.LSPEditDecision{RequestID: "completion-decision", ReviewSequence: completion.Sequence,
		CandidateIndex: found, SHA256: candidate.SHA256, Decision: "approve"}
	applied, err = engine.DecideLSPEdit(t.Context(), run.ID, decision)
	if err != nil || applied.LSPEditReceipt.State != "applied" || applied.LSPEditReceipt.SynchronizationError != "" {
		t.Fatalf("real completion apply: %+v, %v", applied, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "var Completed = NewName\n") {
		t.Fatalf("completion bytes: %q %v", data, err)
	}
	t.Log("real gopls: two-file rename followed by cross-file completion and selected apply, without manual resynchronization")
}
