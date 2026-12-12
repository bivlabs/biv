package server_test

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestModelSchedulerHTTPScopesActiveAndWaitingCalls(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	release := make(chan struct{})
	backend := &capabilityBackend{hold: release, entered: make(chan struct{}, 4)}
	f := newCapabilityFixture(t, backend)
	a, b := canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	clientA := f.register(t, a, "read", "submit")
	clientB := f.register(t, b, "read", "submit")
	for i, workspace := range []string{a, a, b} {
		token := clientA.Token
		if workspace == b {
			token = clientB.Token
		}
		f.submit(t, token, scopedRequest(workspace, "active-"+string(rune('a'+i))))
		select {
		case <-backend.entered:
		case <-ctx.Done():
			t.Fatal("fixture provider did not start")
		}
	}
	queued := f.submit(t, clientA.Token, scopedRequest(a, "queued"))
	for {
		_, events, changed, err := f.engine.Snapshot(queued.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		waiting := false
		for _, event := range events {
			waiting = waiting || event.ModelWait != nil && event.ModelWait.State == "waiting"
		}
		if waiting {
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("fixture did not queue", ctx.Err())
		}
	}
	var own core.ModelSchedulerSnapshot
	data := f.call(t, clientA.Token, "GET", "/v1/scheduler?workspace="+url.QueryEscape(a), nil, 200)
	if err := json.Unmarshal(data, &own); err != nil || len(own.Active) != 2 || len(own.Waiting) != 1 {
		t.Fatalf("owned model scheduling: %s %v", data, err)
	}
	for _, call := range append(own.Active, own.Waiting...) {
		if call.Workspace != a {
			t.Fatal("scheduling observation crossed workspace authority")
		}
	}
	f.call(t, clientA.Token, "GET", "/v1/scheduler", nil, 403)
	f.call(t, clientA.Token, "GET", "/v1/scheduler?workspace="+url.QueryEscape(b), nil, 403)
	f.call(t, "", "GET", "/v1/scheduler?workspace="+url.QueryEscape(a), nil, 401)
	var all core.ModelSchedulerSnapshot
	data = f.call(t, f.operator, "GET", "/v1/scheduler", nil, 200)
	if err := json.Unmarshal(data, &all); err != nil || len(all.Active) != 3 || len(all.Waiting) != 1 {
		t.Fatalf("operator scheduling: %s %v", data, err)
	}
	var capabilities server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &capabilities); err != nil ||
		!slices.Contains(capabilities.Features, server.ModelSchedulingFeature) ||
		!slices.Contains(capabilities.Features, server.ModelOutputLimitFeature) ||
		!slices.Contains(capabilities.Features, server.RunLimitDefaultsFeature) {
		t.Fatal("model scheduling, output-limit or run-limit feature was not negotiated", err)
	}
	close(release)
}
