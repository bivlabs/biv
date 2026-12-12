package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

type proposalBackend struct {
	approvalBackend
	mu    sync.Mutex
	reply string
}

func (b *proposalBackend) Complete(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	if last := in.Messages[len(in.Messages)-1]; last.Role == provider.User && last.Content == "extract" {
		b.mu.Lock()
		defer b.mu.Unlock()
		return provider.Turn{Text: b.reply}, nil
	}
	return provider.Turn{Text: "done"}, nil
}

func TestMemoryProposalCitingAnotherRunReturnsADecision(t *testing.T) {
	backend := &proposalBackend{}
	store, operator := fixtureAuthority(t)
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: t.TempDir(), Control: store,
		Credentials: capabilityCredentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	f := &capabilityFixture{engine: engine, store: store, operator: operator}
	service := server.Server{Engine: engine, Control: store, Stop: func() {}}
	f.host = httptest.NewServer(service.Handler())
	t.Cleanup(f.host.Close)

	workspace := canonicalTestWorkspace(t)
	owner := f.register(t, "/", "read", "submit", "memory.workspace.read", "memory.workspace.write", "memory.user.read", "memory.user.write")
	sourceRequest := scopedRequest(workspace, "source")
	sourceRequest.Prompt, sourceRequest.OwnerInput = "Your careful work matters.", &core.OwnerInput{}
	source := f.submit(t, owner.Token, sourceRequest)
	if settled := waitCapabilityRun(t, engine, source.ID); settled.State != core.Completed {
		t.Fatalf("source run ended %s: %s", settled.State, settled.Error)
	}
	_, events, _, err := engine.Snapshot(source.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var sequence uint64
	for _, event := range events {
		if event.Kind == "message" && event.Message != nil && event.Message.Role == provider.User {
			sequence = event.Sequence
			break
		}
	}
	if sequence == 0 {
		t.Fatal("the source run has no user message")
	}
	proposal, err := json.Marshal(map[string]any{"version": 2, "changes": []memory.ExtractionChange{{
		Op: "add", Type: "fact", Name: "fact-inspection", Scope: "workspace", Kind: "observed",
		Content: "The workspace was inspected.", Reason: "Fixture reason",
		Sources: []memory.ExtractionSource{{RunID: string(source.ID), Sequence: sequence}}}}})
	if err != nil {
		t.Fatal(err)
	}
	backend.mu.Lock()
	backend.reply = string(proposal)
	backend.mu.Unlock()
	request := scopedRequest(workspace, "extraction")
	request.Mode, request.Prompt = "plan", "extract"
	extraction := f.submit(t, owner.Token, request)
	if settled := waitCapabilityRun(t, engine, extraction.ID); settled.State != core.Completed {
		t.Fatalf("extraction ended %s: %s", settled.State, settled.Error)
	}

	data := f.call(t, owner.Token, http.MethodPost, "/v1/memory/proposals",
		core.MemoryDecisionRequest{RunID: extraction.ID}, http.StatusOK)
	var decision core.MemoryDecision
	if err := json.Unmarshal(data, &decision); err != nil {
		t.Fatal(err)
	}
	if len(decision.Items) != 1 || decision.Items[0].Status != "adopted" || decision.Items[0].Entry == nil ||
		len(decision.Items[0].Entry.Metadata.Sources) != 1 || decision.Items[0].Entry.Metadata.Sources[0].RunID != string(source.ID) {
		t.Fatalf("decision = %+v", decision)
	}
	f.call(t, owner.Token, http.MethodGet, "/v1/runs/"+string(source.ID), nil, http.StatusOK)
	identity := memory.ExtractionChange{Op: "add", Type: "identity", Name: "identity-self", Scope: "user", Kind: "explicit",
		Content: "The agent is a careful builder.", Detail: "I am a careful builder.", Reason: "The owner values careful work.",
		Sources: []memory.ExtractionSource{{RunID: string(source.ID), Sequence: sequence, Start: 0, End: len(sourceRequest.Prompt)}}}
	proposal, err = json.Marshal(map[string]any{"version": 2, "changes": []memory.ExtractionChange{identity}})
	if err != nil {
		t.Fatal(err)
	}
	backend.mu.Lock()
	backend.reply = string(proposal)
	backend.mu.Unlock()
	request.RequestID = "identity-extraction"
	extraction = f.submit(t, owner.Token, request)
	if settled := waitCapabilityRun(t, engine, extraction.ID); settled.State != core.Completed {
		t.Fatal(settled.Error)
	}
	var revision uint64
	for range 2 {
		data = f.call(t, owner.Token, http.MethodPost, "/v1/memory/proposals", core.MemoryDecisionRequest{
			RunID: extraction.ID, IdentityBaseline: "I am a careful builder."}, http.StatusOK)
		if err := json.Unmarshal(data, &decision); err != nil {
			t.Fatal(err)
		}
		if len(decision.Items) != 1 || decision.Items[0].Status != "adopted" || decision.Counts.Identity != 1 ||
			revision != 0 && decision.Items[0].Entry.Revision != revision {
			t.Fatalf("identity API decision: %+v", decision)
		}
		revision = decision.Items[0].Entry.Revision
	}
}
