package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

const lspEditBefore = "package sample\nvar old = 1\nvar use = old\n"
const lspEditAfter = "package sample\nvar renamed = 1\nvar use = renamed\n"

func editServer(t *testing.T, engine *core.Engine, workspace string) lsp.Server {
	t.Helper()
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	server, err := engine.LSP.Start(t.Context(), lsp.StartRequest{RequestID: "selected-lsp", Workspace: workspace,
		LanguageID: "go", Argv: []string{os.Args[0], "-test.run=^TestLSPEditHelperProcess$", "--", "--lsp-edit-helper"}})
	if err != nil {
		t.Fatal(err)
	}
	return server
}

func TestReadOnlyModelCanQueryLSPProposalsWithoutApplyingThem(t *testing.T) {
	var serverID string
	var calls atomic.Int32
	results := make(chan provider.Message, 1)
	advertised := make(chan bool, 1)
	engine := budgetEngine(t, backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			found := false
			for _, tool := range input.Tools {
				if tool.Name == "lsp_query" {
					var schema struct {
						Properties map[string]struct {
							Enum []string `json:"enum"`
						} `json:"properties"`
					}
					if err := json.Unmarshal(tool.Parameters, &schema); err != nil {
						return provider.Turn{}, err
					}
					for _, method := range schema.Properties["method"].Enum {
						found = found || method == "rename"
					}
				}
			}
			advertised <- found
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "proposal", Name: "lsp_query",
				Arguments: json.RawMessage(fmt.Sprintf(`{"server_id":%q,"method":"rename","path":"main.go","line":2,"character":5,"include_declaration":false,"new_name":"renamed"}`, serverID))}}}, nil
		}
		for _, message := range input.Messages {
			if message.ToolCallID == "proposal" {
				results <- message
			}
		}
		return provider.Turn{Text: "A proposal was inspected; nothing was applied."}, nil
	}})
	input := request(t)
	input.Mode, input.AllowWrite, input.AllowExec = "plan", false, false
	path := filepath.Join(input.Workspace, "main.go")
	if err := os.WriteFile(path, []byte(lspEditBefore), 0600); err != nil {
		t.Fatal(err)
	}
	server := editServer(t, engine, input.Workspace)
	serverID, input.LSPServers = server.ID, []string{server.ID}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if completed(t, engine, run.ID).State != core.Completed || !<-advertised {
		t.Fatal("the read-only proposal tool was missing or failed")
	}
	select {
	case message := <-results:
		var reply core.LSPQueryReply
		if message.IsError || json.Unmarshal([]byte(message.Content), &reply) != nil ||
			reply.Error != "" || !reply.Result.Current || len(reply.Result.Candidates) != 1 ||
			!reply.Result.Candidates[0].Available {
			t.Fatalf("model did not receive a valid proposal: %+v", message)
		}
	default:
		t.Fatal("missing proposal tool result")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != lspEditBefore {
		t.Fatal("read-only model query changed a file")
	}
}

func editDecision(event core.Event, requestID, decision string) core.LSPEditDecision {
	return core.LSPEditDecision{RequestID: requestID, ReviewSequence: event.Sequence, CandidateIndex: 0,
		SHA256: event.LSPEditReview.Reply.Result.Candidates[0].SHA256, Decision: decision}
}

func TestLSPEditRequiresSelectedDiffWriteGrantAndFreshDocument(t *testing.T) {
	for _, writable := range []bool{false, true} {
		t.Run(map[bool]string{false: "read-only", true: "writable"}[writable], func(t *testing.T) {
			engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
				return provider.Turn{Text: "done"}, nil
			}})
			input := request(t)
			input.AllowWrite = writable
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
			if err != nil || preview.LSPEditReview == nil || len(preview.LSPEditReview.Reply.Result.Candidates) != 1 ||
				!preview.LSPEditReview.Reply.Result.Candidates[0].Available {
				t.Fatalf("edit review: %+v %v", preview, err)
			}
			candidate := preview.LSPEditReview.Reply.Result.Candidates[0]
			if candidate.Files[0].Text != lspEditAfter || !strings.Contains(candidate.Diff.Changes[0].Diff, "+var renamed") {
				t.Fatal("selected preview is not the exact proposed text")
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != lspEditBefore {
				t.Fatal("preview changed a file without an action decision")
			}
			retried, err := engine.ReviewLSPEdit(t.Context(), run.ID, query)
			if err != nil || retried.Sequence != preview.Sequence {
				t.Fatal("preview retry changed its recorded result")
			}
			decision := editDecision(preview, "decision", "approve")
			if !writable {
				if _, err := engine.DecideLSPEdit(t.Context(), run.ID, decision); !errors.Is(err, tools.ErrPermission) {
					t.Fatalf("write grant bypassed: %v", err)
				}
				decision.Decision = "deny"
				denied, err := engine.DecideLSPEdit(t.Context(), run.ID, decision)
				if err != nil || denied.LSPEditReceipt.State != "denied" {
					t.Fatalf("denial not recorded: %+v %v", denied, err)
				}
				return
			}
			wrong := decision
			wrong.SHA256 = strings.Repeat("0", 64)
			if _, err := engine.DecideLSPEdit(t.Context(), run.ID, wrong); !errors.Is(err, core.ErrConflict) {
				t.Fatalf("changed selected hash accepted: %v", err)
			}
			if err := os.WriteFile(path, []byte("other work\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := engine.DecideLSPEdit(t.Context(), run.ID, decision); !errors.Is(err, lsp.ErrConflict) {
				t.Fatalf("stale document accepted: %v", err)
			}
			data, err = os.ReadFile(path)
			if err != nil || string(data) != "other work\n" {
				t.Fatal("stale action overwrote other work")
			}
			if err := os.WriteFile(path, []byte(lspEditBefore), 0600); err != nil {
				t.Fatal(err)
			}
			query.RequestID = "fresh-preview"
			preview, err = engine.ReviewLSPEdit(t.Context(), run.ID, query)
			if err != nil {
				t.Fatal(err)
			}
			decision = editDecision(preview, "fresh-decision", "approve")
			finished, err := engine.DecideLSPEdit(t.Context(), run.ID, decision)
			if err != nil || finished.LSPEditReceipt == nil || finished.LSPEditReceipt.State != "applied" {
				t.Fatalf("selected apply = %+v %v", finished, err)
			}
			again, err := engine.DecideLSPEdit(t.Context(), run.ID, decision)
			if err != nil || again.Sequence != finished.Sequence {
				t.Fatal("identical decision replayed the edit")
			}
			data, err = os.ReadFile(path)
			if err != nil || string(data) != lspEditAfter {
				t.Fatal("selected edit was not applied exactly")
			}
			_, events, _, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			started := 0
			for _, event := range events {
				if event.Kind == "lsp_edit_started" {
					started++
					if event.LSPEditReceipt.State != "attempted" {
						t.Fatal("finish mutated the original attempt receipt")
					}
				}
			}
			if started != 1 {
				t.Fatal("effect did not have exactly one durable attempt")
			}
			raw, _ := json.Marshal(preview)
			if !strings.Contains(string(raw), "9007199254740993123") {
				t.Fatal("LSP native response was lost from durable evidence")
			}
		})
	}
}
