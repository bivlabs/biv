package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

type approvalBackend struct{ calls atomic.Int32 }

func (b *approvalBackend) Complete(context.Context, provider.Input, func(string) error) (provider.Turn, error) {
	if b.calls.Add(1) == 1 {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file",
			Arguments: []byte(`{"path":"marker","content":"pending"}`)}}}, nil
	}
	return provider.Turn{Text: "done"}, nil
}
func (*approvalBackend) BeginOAuth(string) (provider.Login, error) {
	return provider.Login{}, provider.ErrInvalidInput
}
func (*approvalBackend) ExchangeOAuth(context.Context, provider.Login, string) (provider.Credential, error) {
	return provider.Credential{}, provider.ErrInvalidInput
}
func (*approvalBackend) RefreshOAuth(context.Context, provider.Credential) (provider.Credential, error) {
	return provider.Credential{}, provider.ErrInvalidInput
}

type approvalCredentials struct{}

func (approvalCredentials) Get(context.Context, provider.Name, provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: provider.APIKey, AccessToken: "local-fixture"}, nil
}

func TestApprovalHTTPReturnsBoundDecisionAndOriginalRequest(t *testing.T) {
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: approvalCredentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: &approvalBackend{}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	handler := operatorHandler(t, engine)
	request := core.Request{RequestID: "ask", Provider: provider.OpenAI, Auth: provider.APIKey, Model: "fixture",
		Prompt: "write", Workspace: t.TempDir(), Mode: "work", AllowWrite: true, ApprovalPolicy: "ask",
		MaxTurns: 2, MaxTokens: 100, Timeout: 15}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest("POST", "/v1/runs", bytes.NewReader(body)))
	var run core.Run
	if recorder.Code != http.StatusAccepted || json.Unmarshal(recorder.Body.Bytes(), &run) != nil {
		t.Fatalf("submit: %d %s", recorder.Code, recorder.Body)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		_, events, changed, err := engine.Snapshot(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		ready := false
		for _, event := range events {
			ready = ready || event.Kind == "approval_requested"
		}
		if ready {
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("approval request not observed", ctx.Err())
		}
	}
	path := "/v1/runs/" + string(run.ID) + "/approvals"
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest("GET", path, nil))
	var approvals []core.ApprovalView
	if recorder.Code != http.StatusOK || json.Unmarshal(recorder.Body.Bytes(), &approvals) != nil ||
		len(approvals) != 1 || approvals[0].State != "pending" || approvals[0].Requested.Approval == nil {
		t.Fatalf("pending list: %d %s", recorder.Code, recorder.Body)
	}
	a := approvals[0]
	decision := core.ApprovalDecision{RequestID: "decision", ApprovalID: a.ID,
		RequestedSequence: a.Requested.Sequence, SHA256: a.Requested.Approval.SHA256, Decision: "deny"}
	body, err = json.Marshal(decision)
	if err != nil {
		t.Fatal(err)
	}
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest("POST", path, bytes.NewReader(body)))
	var receipt core.Event
	if recorder.Code != http.StatusCreated || json.Unmarshal(recorder.Body.Bytes(), &receipt) != nil ||
		receipt.Kind != "approval_decided" || receipt.ApprovalDecision == nil || *receipt.ApprovalDecision != decision {
		t.Fatalf("decision: %d %s", recorder.Code, recorder.Body)
	}
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest("GET", path, nil))
	if recorder.Code != http.StatusOK || json.Unmarshal(recorder.Body.Bytes(), &approvals) != nil || len(approvals) != 0 {
		t.Fatalf("decided action remains in pending list: %d %s", recorder.Code, recorder.Body)
	}
}
