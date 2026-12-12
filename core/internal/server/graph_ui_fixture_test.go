//go:build ui_live

package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

type graphUIBackend struct {
	approvalBackend
	wrote atomic.Bool
}

func (b *graphUIBackend) Complete(ctx context.Context, input provider.Input, _ func(string) error) (provider.Turn, error) {
	prompt := input.Messages[0].Content
	if prompt == "graph-parent" {
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}
	tokens, zero := int64(12), int64(0)
	usage, err := provider.ParseUsage(provider.OpenAI, &tokens, &tokens, &zero, nil)
	if err != nil {
		return provider.Turn{}, err
	}
	if prompt == "graph-write" && !b.wrote.Swap(true) {
		return provider.Turn{Usage: usage, ToolCalls: []provider.ToolCall{
			{ID: "graph-write", Name: "write_file", Arguments: []byte(`{"path":"graph.txt","content":"graph approved\n"}`)},
		}}, nil
	}
	return provider.Turn{Text: prompt + " finished", Usage: usage}, nil
}

func TestGraphObservationUIFixture(t *testing.T) {
	directory, err := os.MkdirTemp("/tmp", "biv-core-graph-ui-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	profile, workspace := filepath.Join(directory, "data"), filepath.Join(directory, "workspace")
	if err := os.MkdirAll(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, deadline := context.WithTimeout(t.Context(), 15*time.Minute)
	defer deadline()
	coreCtx, stop := context.WithCancel(ctx)
	defer stop()
	listener, release, err := server.Listen(profile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := release(); err != nil {
			t.Error(err)
		}
	}()
	engine, err := activefixture.New(t, coreCtx, core.Config{Directory: profile, Credentials: approvalCredentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: &graphUIBackend{}}})
	if err != nil {
		if closeErr := listener.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal(err)
	}
	defer func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	}()
	run, err := engine.Submit(ctx, core.Request{RequestID: "graph-parent", Provider: provider.OpenAI,
		Auth: provider.APIKey, Model: "local-fixture", Prompt: "graph-parent", Workspace: workspace,
		Mode: "work", AllowWrite: true, ApprovalPolicy: "ask",
		MaxTurns: 2, MaxTokens: 64, Timeout: 900, MaxTasks: 2, TaskTurns: 4})
	if err != nil {
		t.Fatal(err)
	}
	service := server.Server{Engine: engine, Stop: stop}
	if err := service.Serve(coreCtx, listener, func() error {
		data, err := json.Marshal(struct {
			Socket, Workspace string
			RunID             core.RunID
		}{server.Socket(profile), workspace, run.ID})
		if err != nil {
			return err
		}
		_, err = fmt.Printf("GRAPH_UI_READY %s\n", data)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatal("manual controller did not finish", ctx.Err())
	}
	graphs, err := engine.Graphs(run.ID)
	if err != nil || len(graphs) != 1 || graphs[0].State != core.GraphCompleted {
		t.Fatalf("graph did not complete: %+v %v", graphs, err)
	}
	content, err := os.ReadFile(filepath.Join(workspace, "graph.txt"))
	if err != nil || string(content) != "graph approved\n" {
		t.Fatalf("child file effect: %q %v", content, err)
	}
	report, err := engine.Usage(t.Context(), core.UsageSpanQuery{Workspace: workspace, Now: time.Now()})
	if err != nil || len(report.Sources) != 3 {
		t.Fatalf("usage source set: %+v %v", report, err)
	}
	if _, err := fmt.Printf("GRAPH_UI_OK graph=%s child-write=verified sources=%d\n", graphs[0].ID, len(report.Sources)); err != nil {
		t.Fatal(err)
	}
}
