package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/saidfixture"
)

func TestEraseLeavesRunStatusAndListAtOnce(t *testing.T) {
	store, token := fixtureAuthority(t)
	workspace := canonicalTestWorkspace(t)
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: saidfixture.Write(t, workspace), Control: store,
		Credentials: capabilityCredentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: &capabilityBackend{}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	f := &capabilityFixture{engine: engine, store: store, operator: token}
	service := server.Server{Engine: engine, Control: store}
	f.host = httptest.NewServer(service.Handler())
	t.Cleanup(f.host.Close)
	saidfixture.Erase(t, engine, workspace)
	var status core.Run
	body := f.call(t, token, http.MethodGet, "/v1/runs/"+saidfixture.Said, nil, http.StatusOK)
	if err := json.Unmarshal(body, &status); err != nil || status.ID != saidfixture.Said || bytes.Contains(body, []byte(saidfixture.Erased)) {
		t.Fatalf("run status after erasure: %s %v", body, err)
	}
	var runs []core.Run
	body = f.call(t, token, http.MethodGet, "/v1/runs", nil, http.StatusOK)
	if err := json.Unmarshal(body, &runs); err != nil || len(runs) == 0 || bytes.Contains(body, []byte(saidfixture.Erased)) {
		t.Fatalf("run list after erasure: %s %v", body, err)
	}
}
