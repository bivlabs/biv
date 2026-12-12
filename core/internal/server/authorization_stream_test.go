package server_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
)

func TestCapabilityRevocationEndsObservationWithoutCancellingRun(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	backend := &capabilityBackend{hold: release, entered: make(chan struct{}, 1)}
	f := newCapabilityFixture(t, backend)
	workspace := canonicalTestWorkspace(t)
	client := f.register(t, workspace, "read", "submit")
	run := f.submit(t, client.Token, scopedRequest(workspace, "active"))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case <-backend.entered:
	case <-ctx.Done():
		t.Fatal("provider fixture was not entered")
	}
	request, err := http.NewRequestWithContext(ctx, "GET", f.host.URL+"/v1/runs/"+string(run.ID)+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+client.Token)
	response, err := f.host.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatal("authorized observation was denied", response.StatusCode)
	}
	var event core.Event
	decoder := json.NewDecoder(response.Body)
	if err := decoder.Decode(&event); err != nil || event.RunID != run.ID {
		t.Fatal("initial observation missing", err)
	}
	f.call(t, f.operator, "DELETE", "/v1/client-sessions/"+client.Client.ID, nil, 200)
	ended := make(chan error, 1)
	go func() {
		for {
			err := decoder.Decode(&event)
			if err != nil {
				ended <- err
				return
			}
		}
	}()
	select {
	case err := <-ended:
		if err != io.EOF {
			t.Fatalf("revoked stream did not finish cleanly: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("revoked observer remained connected")
	}
	actual, _, _, err := f.engine.Snapshot(run.ID, 0)
	if err != nil || actual.State != core.Running {
		t.Fatal("revocation cancelled already admitted work", actual.State, err)
	}
	f.call(t, client.Token, "GET", "/v1/runs", nil, 401)
	unblock()
	if final := waitCapabilityRun(t, f.engine, run.ID); final.State != core.Completed {
		t.Fatal("runtime lost ownership after observer revocation", final.State)
	}
}
