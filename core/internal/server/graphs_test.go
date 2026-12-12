package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

type graphHTTPBackend struct{ approvalBackend }

func (*graphHTTPBackend) Complete(ctx context.Context, input provider.Input, _ func(string) error) (provider.Turn, error) {
	if input.Messages[0].Content == "parent" {
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}
	return provider.Turn{Text: input.Messages[0].Content + " done"}, nil
}

func TestGraphHTTPAdmitsOnceAndReportsActualNodeOutcomes(t *testing.T) {
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: approvalCredentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: &graphHTTPBackend{}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	parent, err := engine.Submit(t.Context(), core.Request{RequestID: "parent", Provider: provider.OpenAI,
		Auth: provider.APIKey, Model: "fixture", Prompt: "parent", Workspace: t.TempDir(), Mode: "plan",
		MaxTurns: 2, MaxTokens: 64, Timeout: 20, MaxTasks: 2, TaskTurns: 2})
	if err != nil {
		t.Fatal(err)
	}
	request := core.GraphRequest{RequestID: "graph", Nodes: []core.GraphNode{
		{Task: core.TaskRequest{RequestID: "a", Prompt: "a", Mode: "plan", MaxTurns: 1, MaxTokens: 64, Timeout: 10}},
		{Task: core.TaskRequest{RequestID: "b", Prompt: "b", Mode: "plan", MaxTurns: 1, MaxTokens: 64, Timeout: 10}, After: []string{"a"}},
	}}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	handler := operatorHandler(t, engine)
	path := "/v1/runs/" + string(parent.ID) + "/graphs"
	var receipt core.Event
	for range 2 {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body)))
		var event core.Event
		if recorder.Code != http.StatusCreated || json.Unmarshal(recorder.Body.Bytes(), &event) != nil || event.Graph == nil {
			t.Fatalf("graph admission: %d %s", recorder.Code, recorder.Body)
		}
		if receipt.Graph != nil && (receipt.Graph.ID != event.Graph.ID || receipt.Sequence != event.Sequence) {
			t.Fatal("graph retry changed its original admission")
		}
		receipt = event
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		_, _, changed, err := engine.Snapshot(parent.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		graph, err := engine.Graph(ctx, parent.ID, receipt.Graph.ID)
		if err != nil {
			t.Fatal(err)
		}
		if graph.State == core.GraphCompleted {
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("graph did not finish", ctx.Err())
		}
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path+"/"+receipt.Graph.ID, nil))
	var graph core.GraphView
	if recorder.Code != http.StatusOK || json.Unmarshal(recorder.Body.Bytes(), &graph) != nil ||
		graph.State != core.GraphCompleted || len(graph.Nodes) != 2 {
		t.Fatalf("graph status: %d %s", recorder.Code, recorder.Body)
	}
	for _, node := range graph.Nodes {
		if node.State != core.GraphCompleted || node.Sequence == 0 || node.RunID == "" {
			t.Fatalf("node outcome missing: %+v", node)
		}
	}
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, path+"/"+receipt.Graph.ID+"/cancel", nil))
	if recorder.Code != http.StatusAccepted || json.Unmarshal(recorder.Body.Bytes(), &graph) != nil ||
		graph.State != core.GraphCompleted || graph.CancelRequested {
		t.Fatalf("completed work mislabeled cancelled: %d %s", recorder.Code, recorder.Body)
	}
}
