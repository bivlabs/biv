package core_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestGraphCommandFixture(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "graph-command-fixture" {
		return
	}
	conn, err := net.DialTimeout("unix", os.Args[len(os.Args)-1], 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, conn); err != nil {
		t.Fatal(err)
	}
}

func TestGraphWriterWaitsForActiveParentEffectAndReadDoesNot(t *testing.T) {
	directory, err := os.MkdirTemp("", "pp-graph-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	socket := filepath.Join(directory, "ready.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	connections := make(chan net.Conn, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			connections <- conn
		}
	}()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	arguments, err := json.Marshal(struct {
		Argv    []string `json:"argv"`
		Timeout int      `json:"timeout_seconds"`
	}{[]string{executable, "-test.run=^TestGraphCommandFixture$", "--", "graph-command-fixture", socket}, 5})
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan string, 2)
	var parents atomic.Int32
	engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "work" {
			if parents.Add(1) == 1 {
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "command", Name: "run_command", Arguments: arguments}}}, nil
			}
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}
		started <- in.Messages[0].Content
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	input.AllowExec, input.AllowWrite, input.MaxTasks, input.TaskTurns = true, true, 2, 4
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	var conn net.Conn
	select {
	case conn = <-connections:
	case <-time.After(5 * time.Second):
		t.Fatal("parent command did not enter its effect")
	}
	defer conn.Close()
	writer := graphNode("writer")
	writer.Task.Mode, writer.Task.AllowWrite = "work", true
	receipt, err := engine.SubmitGraph(t.Context(), parent.ID, core.GraphRequest{
		RequestID: "effect", Nodes: []core.GraphNode{writer, graphNode("reader")}})
	if err != nil {
		t.Fatal(err)
	}
	if got := graphStarted(t, started); got != "reader" {
		t.Fatalf("graph writer overlapped parent effect: %s", got)
	}
	view, err := engine.Graph(t.Context(), parent.ID, receipt.Graph.ID)
	if err != nil || view.Nodes[0].State != core.GraphWaiting {
		t.Fatalf("writer bypassed active effect: %+v %v", view, err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if got := graphStarted(t, started); got != "writer" {
		t.Fatal(got)
	}
	if view := graphTerminal(t, engine, receipt); view.State != core.GraphCompleted {
		t.Fatal(view)
	}
}
