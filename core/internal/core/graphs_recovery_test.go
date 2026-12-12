package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestGraphRestartRetainsOriginalNativeReceiptAndNeverStartsQueuedWork(t *testing.T) {
	started := make(chan string, 2)
	var calls atomic.Int32
	engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		calls.Add(1)
		if in.Messages[0].Content != "work" {
			started <- in.Messages[0].Content
		}
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}})
	input := request(t)
	input.MaxTasks, input.TaskTurns = 3, 6
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	graph := core.GraphRequest{RequestID: "recover", Nodes: []core.GraphNode{
		graphNode("a"), graphNode("b", "a"), graphNode("c", "b")}}
	receipt, err := engine.SubmitGraph(t.Context(), parent.ID, graph)
	if err != nil {
		t.Fatal(err)
	}
	if got := graphStarted(t, started); got != "a" {
		t.Fatal(got)
	}
	directory := t.TempDir()
	if err := os.MkdirAll(filepath.Join(directory, "runs"), 0700); err != nil {
		t.Fatal(err)
	}
	var original []byte
	for _, run := range engine.List() {
		_, events, _, err := engine.Snapshot(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		var journal bytes.Buffer
		for _, event := range events {
			data, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			if event.Kind == "graph_submitted" {
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(data, &fields); err != nil {
					t.Fatal(err)
				}
				fields["future_receipt"] = json.RawMessage(`{"cursor":"native-cursor","unknown":[1,{"keep":true}]}`)
				fields["message"] = json.RawMessage(`{"role":"assistant","content":"","native":{"provider":"openai","blocks":[{"type":"reasoning","encrypted_content":"opaque-native","future_native":7}]}}`)
				var graphFields map[string]json.RawMessage
				if err := json.Unmarshal(fields["graph"], &graphFields); err != nil {
					t.Fatal(err)
				}
				graphFields["future_graph"] = json.RawMessage(`{"retain":"nested"}`)
				fields["graph"], err = json.Marshal(graphFields)
				if err != nil {
					t.Fatal(err)
				}
				data, err = json.Marshal(fields)
				if err != nil {
					t.Fatal(err)
				}
				original = append([]byte(nil), data...)
			}
			journal.Write(data)
			journal.WriteByte('\n')
		}
		if err := os.WriteFile(filepath.Join(directory, "runs", string(run.ID)+".jsonl"), journal.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var replayed atomic.Int32
	recovered, err := newTestEngine(t, t.Context(), core.Config{Directory: directory, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(context.Context, provider.Input) (provider.Turn, error) {
			replayed.Add(1)
			return provider.Turn{}, errors.New("restart must not launch generation")
		}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := recovered.Close(); err != nil {
			t.Error(err)
		}
	})
	view, err := recovered.Graph(t.Context(), parent.ID, receipt.Graph.ID)
	if err != nil || view.Nodes[0].State != core.GraphInterrupted || view.Nodes[1].State != core.GraphBlocked ||
		view.Nodes[2].State != core.GraphBlocked || !reflect.DeepEqual(view.Request, graph) {
		t.Fatalf("recovery lost honest state or original request: %+v %v", view, err)
	}
	for i, node := range view.Nodes {
		if node.RunID != receipt.Graph.Nodes[i].RunID || node.TaskRequestID != receipt.Graph.Nodes[i].TaskRequestID {
			t.Fatal("restart changed graph identity namespace or run links")
		}
	}
	retry, err := recovered.SubmitGraph(t.Context(), parent.ID, graph)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(retry)
	if err != nil || len(original) == 0 || !bytes.Equal(data, original) {
		t.Fatalf("retry lost unknown/native admission JSON: %s %v", data, err)
	}
	if replayed.Load() != 0 {
		t.Fatalf("restarted graph executed %d model calls", replayed.Load())
	}
	list, err := recovered.Tasks(parent.ID)
	if err != nil || list.ReservedTasks != 3 || list.ReservedTurns != 6 {
		t.Fatalf("restart lost reservations: %+v %v", list, err)
	}
}

func TestGraphCoreCloseSettlesQueuedRunsAndRetainsCancellationAfterRestart(t *testing.T) {
	started := make(chan string, 2)
	config := core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
			if in.Messages[0].Content != "work" {
				started <- in.Messages[0].Content
			}
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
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
	input.MaxTasks, input.TaskTurns = 2, 4
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := engine.SubmitGraph(t.Context(), parent.ID, core.GraphRequest{
		RequestID: "close", Nodes: []core.GraphNode{graphNode("a"), graphNode("b", "a")}})
	if err != nil {
		t.Fatal(err)
	}
	if got := graphStarted(t, started); got != "a" {
		t.Fatal(got)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine = nil
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	view, err := engine.Graph(t.Context(), parent.ID, receipt.Graph.ID)
	if err != nil || view.State != core.GraphCancelled {
		t.Fatalf("close/restart changed terminal cancellation: %+v %v", view, err)
	}
	for _, node := range view.Nodes {
		if node.State != core.GraphCancelled {
			t.Fatal(node)
		}
	}
	select {
	case name := <-started:
		t.Fatalf("close/restart launched queued work: %s", name)
	default:
	}
}
