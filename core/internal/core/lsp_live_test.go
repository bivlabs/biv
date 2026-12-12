//go:build lsp_live

package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestSelectedLanguageServerReachesModelToolBoundary(t *testing.T) {
	executable, err := exec.LookPath("gopls")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOSUMDB", "off")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	input := request(t)
	input.Mode, input.Timeout = "plan", 45
	for name, text := range map[string]string{
		"go.mod":  "module example.test/model-lsp\n\ngo 1.26.0\n",
		"main.go": "package sample\n\nconst Answer = 42\n\nfunc Value() int { return Answer }\n",
	} {
		if err := os.WriteFile(filepath.Join(input.Workspace, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var calls atomic.Int32
	inputs := make(chan provider.Input, 2)
	var serverID string
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		inputs <- in
		if calls.Add(1) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "selected", Name: "lsp_query", Arguments: json.RawMessage(fmt.Sprintf(
					`{"server_id":%q,"method":"definition","path":"main.go","line":5,"character":27,"include_declaration":false}`, serverID))},
				{ID: "unselected", Name: "lsp_query", Arguments: json.RawMessage(
					`{"server_id":"other","method":"definition","path":"main.go","line":5,"character":27,"include_declaration":false}`)},
			}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	server, err := engine.LSP.Start(t.Context(), lsp.StartRequest{RequestID: "live-model-lsp",
		Workspace: input.Workspace, LanguageID: "go", Argv: []string{executable, "serve"}})
	if err != nil || server.State != "running" {
		t.Fatalf("start: %+v %v", server, err)
	}
	serverID, input.LSPServers = server.ID, []string{server.ID}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	for {
		final, _, changed, err := engine.Snapshot(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		if final.State != core.Running {
			if final.State != core.Completed {
				t.Fatalf("model LSP run: %+v", final)
			}
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("run did not reach terminal state", ctx.Err())
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("provider fixture calls: %d", calls.Load())
	}
	first, second := <-inputs, <-inputs
	found := false
	for _, tool := range first.Tools {
		if tool.Name == "lsp_query" {
			found = true
		}
	}
	if !found {
		t.Fatal("selected server did not expose the read-only tool")
	}
	results := map[string]provider.Message{}
	for _, message := range second.Messages {
		if message.Role == provider.ToolRole {
			results[message.ToolCallID] = message
		}
	}
	var reply core.LSPQueryReply
	if err := json.Unmarshal([]byte(results["selected"].Content), &reply); err != nil ||
		results["selected"].IsError || reply.Error != "" || !reply.Result.Current || reply.Result.ServerID != server.ID {
		t.Fatalf("model result: %+v %v", results["selected"], err)
	}
	var locations []struct {
		URI   string `json:"uri"`
		Range struct {
			Start struct {
				Line      int `json:"line"`
				Character int `json:"character"`
			} `json:"start"`
		} `json:"range"`
	}
	if err := json.Unmarshal(reply.Result.Payload, &locations); err != nil || len(locations) != 1 ||
		locations[0].URI != reply.Result.URI || locations[0].Range.Start.Line != 2 || locations[0].Range.Start.Character != 6 {
		t.Fatalf("real definition: %s %v", reply.Result.Payload, err)
	}
	if !results["unselected"].IsError {
		t.Fatal("model queried an unselected server")
	}
	t.Logf("actual gopls result crossed model/tool boundary: server=%s version=%d current=%t",
		reply.Result.ServerID, reply.Result.DocumentVersion, reply.Result.Current)
}
