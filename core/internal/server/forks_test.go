package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

type forkHTTPBackend struct {
	approvalBackend
	inputs chan provider.Input
}

func (b *forkHTTPBackend) Complete(_ context.Context, input provider.Input, _ func(string) error) (provider.Turn, error) {
	b.inputs <- input
	return provider.Turn{Text: "HTTP source answer"}, nil
}

func TestForkHTTPStartsIndependentSessionWithPinnedConversation(t *testing.T) {
	adapter := &forkHTTPBackend{inputs: make(chan provider.Input, 2)}
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: approvalCredentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	handler := operatorHandler(t, engine)
	submit := func(request core.Request) core.Run {
		t.Helper()
		body, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest("POST", "/v1/runs", bytes.NewReader(body)))
		var receipt core.Run
		if recorder.Code != http.StatusAccepted || json.Unmarshal(recorder.Body.Bytes(), &receipt) != nil {
			t.Fatalf("submit: %d %s", recorder.Code, recorder.Body)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		for {
			run, _, changed, err := engine.Snapshot(receipt.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			if run.State != core.Running {
				if run.State != core.Completed {
					t.Fatalf("run failed: %+v", run)
				}
				return run
			}
			select {
			case <-changed:
			case <-ctx.Done():
				t.Fatal("run did not complete", ctx.Err())
			}
		}
	}
	request := core.Request{RequestID: "source", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
		Prompt: "source", Workspace: t.TempDir(), Mode: "work", MaxTurns: 1, MaxTokens: 100, Timeout: 10}
	source := submit(request)
	request.RequestID, request.Prompt, request.ApprovalPolicy = "branch", "new branch question", "ask"
	request.Fork = &core.ForkReference{RunID: source.ID, Sequence: source.Sequence}
	branch := submit(request)
	if branch.SessionID == source.SessionID || branch.SessionID != core.SessionID(branch.ID) ||
		branch.Request.Fork == nil || *branch.Request.Fork != *request.Fork || branch.Request.ApprovalPolicy != "ask" {
		t.Fatalf("fork receipt: %+v", branch)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var input provider.Input
	for range 2 {
		select {
		case input = <-adapter.inputs:
		case <-ctx.Done():
			t.Fatal("both model inputs were not observed", ctx.Err())
		}
	}
	var messages []string
	for _, message := range input.Messages {
		messages = append(messages, message.Content)
	}
	if !reflect.DeepEqual(messages, []string{"source", "HTTP source answer", "new branch question"}) {
		t.Fatalf("fork context lost at HTTP boundary: %q", messages)
	}
}
