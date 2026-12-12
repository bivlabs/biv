package core_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestMissingLanguageServerFailsBeforeGeneration(t *testing.T) {
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		calls.Add(1)
		return provider.Turn{Text: "unexpected"}, nil
	}})
	input := request(t)
	input.LSPServers = []string{"missing-server"}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Failed || calls.Load() != 0 {
		t.Fatalf("missing server silently ignored: %+v calls=%d", final, calls.Load())
	}
}

func TestCodeMapAnswersAWorkspaceFileWithoutAServerID(t *testing.T) {
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	var calls atomic.Int32
	required := make(chan []string, 1)
	replies := make(chan provider.Message, 2)
	engine := budgetEngine(t, backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			var schema struct {
				Required []string `json:"required"`
			}
			for _, tool := range input.Tools {
				if tool.Name == "lsp_query" {
					if err := json.Unmarshal(tool.Parameters, &schema); err != nil {
						return provider.Turn{}, err
					}
				}
			}
			required <- schema.Required
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "go", Name: "lsp_query", Arguments: json.RawMessage(`{"method":"rename","path":"main.go","line":2,"character":5,"include_declaration":false,"new_name":"renamed"}`)},
				{ID: "text", Name: "lsp_query", Arguments: json.RawMessage(`{"method":"definition","path":"notes.txt","line":1,"character":1,"include_declaration":false}`)},
			}}, nil
		}
		for _, message := range input.Messages {
			if message.ToolCallID == "go" || message.ToolCallID == "text" {
				replies <- message
			}
		}
		return provider.Turn{Text: "done"}, nil
	}})
	engine.CodeMap = lsp.NewCodeMap(engine.LSP, lsp.CodeMapConfig{Languages: []lsp.Language{{Name: "Go",
		Server: "fixture-server", Args: []string{"-test.run=^TestLSPEditHelperProcess$", "--", "--lsp-edit-helper"},
		LanguageIDs: map[string]string{".go": "go"}}},
		Find: func(string) (string, error) { return os.Args[0], nil }, Now: time.Now, Idle: time.Hour, PerWorkspace: 2})
	input := request(t)
	input.Mode, input.AllowWrite, input.AllowExec, input.CodeMap = "plan", false, false, true
	if err := os.WriteFile(filepath.Join(input.Workspace, "main.go"), []byte(lspEditBefore), 0o600); err != nil {
		t.Fatal(err)
	}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("code map run failed: %s", final.Error)
	}
	if fields := <-required; len(fields) == 0 || slices.Contains(fields, "server_id") {
		t.Fatalf("lsp_query was missing or still required a server: %v", fields)
	}
	for range 2 {
		message := <-replies
		if message.ToolCallID == "text" {
			if !message.IsError {
				t.Fatalf("a file of no known language was answered: %+v", message)
			}
			continue
		}
		var reply core.LSPQueryReply
		if message.IsError || json.Unmarshal([]byte(message.Content), &reply) != nil || reply.Error != "" ||
			len(reply.Result.Candidates) != 1 {
			t.Fatalf("the code map did not answer from the language's server: %+v", message)
		}
		server, err := engine.LSP.Snapshot(reply.Result.ServerID)
		if err != nil || server.State != "running" || server.Request.Workspace != run.Request.Workspace {
			t.Fatalf("the answer did not come from the workspace's code-map server: %+v %v", server, err)
		}
	}
}

func TestCodeMapAnswersCodeNamesInShortLines(t *testing.T) {
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	var calls atomic.Int32
	firsts := make(chan provider.Input, 1)
	asked := []string{"early", "diagnostics", "symbols", "ruby", "definition", "zero", "action"}
	replies := make(chan provider.Message, len(asked))
	engine := budgetEngine(t, backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
		switch calls.Add(1) {
		case 1:
			firsts <- input
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "early", Name: "lsp_query", Arguments: json.RawMessage(`{"method":"diagnostics"}`)},
				{ID: "first", Name: "write_file", Arguments: json.RawMessage(`{"path":"main.go","content":"package sample\n"}`)},
				{ID: "outside", Name: "write_file", Arguments: json.RawMessage(`{"path":"../outside.go","content":"package sample\n"}`)},
				{ID: "write", Name: "write_file", Arguments: json.RawMessage(`{"path":"main.go","content":"package sample\nvar broken = x\n"}`)},
			}}, nil
		case 2:
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "diagnostics", Name: "lsp_query", Arguments: json.RawMessage(`{"method":"diagnostics"}`)},
				{ID: "symbols", Name: "lsp_query", Arguments: json.RawMessage(`{"method":"symbols","path":"main.go","name":"broken"}`)},
				{ID: "ruby", Name: "lsp_query", Arguments: json.RawMessage(`{"method":"references","path":"tool.rb"}`)},
				{ID: "definition", Name: "lsp_query", Arguments: json.RawMessage(`{"method":"definition","path":"main.go","line":2,"character":5}`)},
				{ID: "zero", Name: "lsp_query", Arguments: json.RawMessage(`{"method":"definition","path":"main.go","line":0,"character":5}`)},
				{ID: "action", Name: "lsp_query", Arguments: json.RawMessage(`{"method":"code_action","path":"main.go","line":2,"character":5,"end_line":2,"end_character":11}`)},
			}}, nil
		}
		for _, message := range input.Messages {
			if slices.Contains(asked, message.ToolCallID) {
				replies <- message
			}
		}
		return provider.Turn{Text: "done"}, nil
	}})
	engine.CodeMap = lsp.NewCodeMap(engine.LSP, lsp.CodeMapConfig{Languages: []lsp.Language{{Name: "Go",
		Server: "fixture-server", Args: []string{"-test.run=^TestLSPEditHelperProcess$", "--", "--lsp-edit-helper"},
		LanguageIDs: map[string]string{".go": "go"}}, {Name: "Ruby", Server: "missing-ruby-server",
		LanguageIDs: map[string]string{".rb": "ruby"}}},
		Find: func(name string) (string, error) {
			if name == "missing-ruby-server" {
				return "", os.ErrNotExist
			}
			return os.Args[0], nil
		}, Now: time.Now, Idle: time.Hour, PerWorkspace: 2})
	input := request(t)
	input.AllowWrite, input.CodeMap, input.MaxTurns = true, true, 4
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("code map run failed: %s", final.Error)
	}
	first := <-firsts
	if !strings.Contains(first.System, "lsp_query positions are 1-based, like every answer") {
		t.Fatalf("the run's instructions do not say positions are 1-based: %s", first.System)
	}
	var tool provider.Tool
	for _, offered := range first.Tools {
		if offered.Name == "lsp_query" {
			tool = offered
		}
	}
	var schema struct {
		Properties struct {
			Method struct {
				Enum []string `json:"enum"`
			} `json:"method"`
			Line struct {
				Minimum int `json:"minimum"`
			} `json:"line"`
			Name *json.RawMessage `json:"name"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(tool.Parameters, &schema); err != nil || !slices.Equal(schema.Required, []string{"method"}) ||
		!slices.Contains(schema.Properties.Method.Enum, "symbols") || schema.Properties.Name == nil || schema.Properties.Line.Minimum != 1 ||
		!strings.Contains(tool.Description, "prefer it to text search for code names") ||
		!strings.Contains(tool.Description, "Keep text search for literal strings") ||
		!strings.Contains(tool.Description, "positions are 1-based, like every answer") {
		t.Fatalf("lsp_query does not offer the code map's name queries: %s %s %v", tool.Description, tool.Parameters, err)
	}
	got := map[string]provider.Message{}
	for range asked {
		message := <-replies
		got[message.ToolCallID] = message
	}
	for id, text := range map[string]string{"early": "has written no file yet", "ruby": "(missing-ruby-server) is not installed",
		"zero": "line is 1-based"} {
		if !got[id].IsError || !strings.Contains(got[id].Content, text) {
			t.Fatalf("%s did not fail with %q: %+v", id, text, got[id])
		}
	}
	var action core.LSPQueryReply
	if got["action"].IsError || json.Unmarshal([]byte(got["action"].Content), &action) != nil || action.Error != "" {
		t.Fatalf("a 1-based code action range was not asked zero-based: %+v", got["action"])
	}
	for id, want := range map[string]lsp.Answer{
		"symbols":     {Method: "symbols", Total: 1, Lines: []string{"main.go:2:5: variable broken"}},
		"diagnostics": {Method: "diagnostics", Total: 1, Lines: []string{"main.go:2:14: error: undefined: x"}, Files: []string{"main.go"}},
		"definition":  {Method: "definition", Total: 1, Lines: []string{"main.go:2:5: var broken = x"}},
	} {
		var reply core.CodeMapReply
		if got[id].IsError || json.Unmarshal([]byte(got[id].Content), &reply) != nil || !reflect.DeepEqual(reply, core.CodeMapReply{Result: want}) {
			t.Fatalf("%s answered %+v, want %+v", id, got[id], want)
		}
	}
}
