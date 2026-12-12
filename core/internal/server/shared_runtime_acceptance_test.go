package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func TestSharedRuntimeAcceptanceDisconnectAndStopRespectCapabilities(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	release := make(chan struct{})
	adapter := &capabilityBackend{hold: release, entered: make(chan struct{}, 2)}
	store, token := fixtureAuthority(t)
	engine, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Control: store,
		Credentials: capabilityCredentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter},
		ModelConcurrency: core.ModelConcurrency{Total: 2, PerWorkspace: 1, PerAuthRoute: 2}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	f := &capabilityFixture{engine: engine, store: store, operator: token}
	handler := (&server.Server{Engine: engine, Control: store, Stop: func() { f.stopped.Store(true) }}).Handler()
	detached := make(chan struct{}, 1)
	f.host = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r)
		if r.URL.Path == "/v1/runs/"+r.PathValue("id")+"/events" {
			detached <- struct{}{}
		}
	}))
	t.Cleanup(f.host.Close)
	a, b := canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	clientA := f.register(t, a, "read", "submit", "control")
	clientB := f.register(t, b, "read", "submit", "control")
	runA := f.submit(t, clientA.Token, scopedRequest(a, "detach-a"))
	runB := f.submit(t, clientB.Token, scopedRequest(b, "continue-b"))
	for range 2 {
		select {
		case <-adapter.entered:
		case <-ctx.Done():
			t.Fatal("both independent sessions did not reach generation", ctx.Err())
		}
	}
	if runA.SessionID == runB.SessionID || clientA.Client.ID == clientB.Client.ID {
		t.Fatal("fixture did not create independent sessions and capabilities")
	}
	streamCtx, stopStream := context.WithCancel(ctx)
	defer stopStream()
	request, err := http.NewRequestWithContext(streamCtx, http.MethodGet,
		f.host.URL+"/v1/runs/"+string(runA.ID)+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+clientA.Token)
	response, err := f.host.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var event core.Event
	if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&event) != nil || event.RunID != runA.ID {
		t.Fatal("authorized observer did not receive its own initial event")
	}
	stopStream()
	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-detached:
	case <-ctx.Done():
		t.Fatal("server did not acknowledge the disconnected observer", ctx.Err())
	}
	for _, run := range []core.Run{runA, runB} {
		if actual, _, err := engine.Status(run.ID); err != nil || actual.State != core.Running {
			t.Fatal("detaching an observer cancelled admitted work", actual, err)
		}
	}
	for _, pair := range []struct {
		token string
		other core.Run
	}{{clientA.Token, runB}, {clientB.Token, runA}} {
		f.call(t, pair.token, "GET", "/v1/runs/"+string(pair.other.ID), nil, 403)
		f.call(t, pair.token, "POST", "/v1/runs/"+string(pair.other.ID)+"/cancel", nil, 403)
		f.call(t, pair.token, "POST", "/v1/shutdown", nil, 403)
	}
	var own core.ModelSchedulerSnapshot
	data := f.call(t, clientB.Token, "GET", "/v1/scheduler?workspace="+url.QueryEscape(b), nil, 200)
	if err := json.Unmarshal(data, &own); err != nil || len(own.Active) != 1 ||
		own.Active[0].RunID != runB.ID || own.Active[0].Workspace != b || len(own.Waiting) != 0 {
		t.Fatalf("scheduler leaked another active workspace after detach: %s %v", data, err)
	}
	f.call(t, clientA.Token, "POST", "/v1/runs/"+string(runA.ID)+"/cancel", nil, http.StatusAccepted)
	if final := waitCapabilityRun(t, engine, runA.ID); final.State != core.Cancelled {
		t.Fatal("authorized stop did not cancel its intended run", final)
	}
	if actual, _, err := engine.Status(runB.ID); err != nil || actual.State != core.Running {
		t.Fatal("another capability's stop cancelled unrelated work", actual, err)
	}
	close(release)
	if final := waitCapabilityRun(t, engine, runB.ID); final.State != core.Completed {
		t.Fatal("unrelated work did not complete after observer detach and stop", final)
	}
	replayed := f.submit(t, clientA.Token, scopedRequest(a, "detach-a"))
	if replayed.ID != runA.ID || replayed.State != core.Cancelled || adapter.calls.Load() != 2 || f.stopped.Load() {
		t.Fatal("stopped work restarted or an ordinary client stopped the service", replayed)
	}
}
