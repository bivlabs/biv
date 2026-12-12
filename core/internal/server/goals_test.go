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
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/policy"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func TestGoalHTTPKeepsAdmissionControlsAndEventCursors(t *testing.T) {
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	workspace := t.TempDir()
	intent, err := engine.Intents.Apply(t.Context(), intents.Change{ID: "intent", RequestID: "intake",
		Workspace: workspace, Document: json.RawMessage(`{"version":1,"original":{"text":"Inspect the fixture"},"caller":{"kind":"agent","id":"fixture"},"native":9007199254740993}`)})
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := engine.Policies.Install("/usr/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	pin := intent.Reference()
	spec := core.GoalSpec{RequestID: "admission",
		Template: core.Request{RequestID: "template", Provider: provider.OpenAI, Auth: provider.APIKey,
			Model: "fixture", Mode: "plan", Workspace: workspace, Prompt: "Inspect the fixture",
			Intent: &pin, MaxTurns: 2, MaxTokens: 100, Timeout: 10},
		Policy: policy.Selection{SHA256: artifact.SHA256},
		Limits: core.GoalLimits{Runs: 2, ModelCalls: 2, Decisions: 2, Deadline: time.Now().UTC().Add(time.Hour)}}
	handler := operatorHandler(t, engine)
	body, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	post := httptest.NewRecorder()
	handler.ServeHTTP(post, httptest.NewRequest(http.MethodPost, "/v1/goals", bytes.NewReader(body)))
	if post.Code != http.StatusCreated || !bytes.Contains(post.Body.Bytes(), []byte("9007199254740993")) {
		t.Fatalf("goal admission: %d %s", post.Code, post.Body.String())
	}
	var admitted core.GoalEvent
	if err := json.Unmarshal(post.Body.Bytes(), &admitted); err != nil {
		t.Fatal(err)
	}
	if admitted.Goal.State != core.GoalHeld || admitted.Goal.AssignedAPI || admitted.Actor != "local_api" || admitted.Human != "unverified" {
		t.Fatalf("declared agent admitted paid autonomous work: %+v", admitted)
	}
	again := httptest.NewRecorder()
	handler.ServeHTTP(again, httptest.NewRequest(http.MethodPost, "/v1/goals", bytes.NewReader(body)))
	if again.Code != http.StatusCreated || !bytes.Equal(post.Body.Bytes(), again.Body.Bytes()) {
		t.Fatal("replayed creation changed the original receipt")
	}
	prefix := "/v1/goals/" + admitted.GoalID
	for _, tc := range []struct {
		path   string
		status int
	}{
		{prefix, http.StatusOK}, {"/v1/goals/missing", http.StatusNotFound},
		{prefix + "/events?after=bad", http.StatusBadRequest}, {prefix + "/events?after=9", http.StatusBadRequest},
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if response.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.path, response.Code, response.Body.String())
		}
	}
	change := core.GoalChange{RequestID: "resume", ExpectedControl: 1, Action: "resume"}
	body, err = json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	refused := httptest.NewRecorder()
	handler.ServeHTTP(refused, httptest.NewRequest(http.MethodPost, prefix+"/controls", bytes.NewReader(body)))
	if refused.Code != http.StatusConflict {
		t.Fatalf("unassigned resume: %d %s", refused.Code, refused.Body.String())
	}
	change.RequestID, change.Action, change.Reason = "assign", "assign", "Owner assigned this exact task"
	body, err = json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	control := httptest.NewRecorder()
	handler.ServeHTTP(control, httptest.NewRequest(http.MethodPost, prefix+"/controls", bytes.NewReader(body)))
	if control.Code != http.StatusCreated {
		t.Fatalf("assignment: %d %s", control.Code, control.Body.String())
	}
	var assigned core.GoalEvent
	if err := json.Unmarshal(control.Body.Bytes(), &assigned); err != nil {
		t.Fatal(err)
	}
	if !assigned.Goal.AssignedAPI || assigned.Goal.State != core.GoalHeld || assigned.Goal.ControlRevision != 2 {
		t.Fatalf("assignment activated work or lost CAS revision: %+v", assigned)
	}
	testServer := httptest.NewServer(handler)
	defer testServer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, testServer.URL+prefix+"/events?after=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := testServer.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			t.Error(err)
		}
	}()
	var event json.RawMessage
	if err := json.NewDecoder(response.Body).Decode(&event); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.TrimSpace(event), bytes.TrimSpace(control.Body.Bytes())) {
		t.Fatalf("cursor stream reconstructed or repeated the wrong event: %s", event)
	}
}
