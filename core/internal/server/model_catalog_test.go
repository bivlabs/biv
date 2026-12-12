package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/openai"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

type catalogTransport func(*http.Request) (*http.Response, error)

func (f catalogTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newCatalogHTTPFixture(t *testing.T, native http.HandlerFunc) *capabilityFixture {
	t.Helper()
	upstream := httptest.NewServer(native)
	t.Cleanup(upstream.Close)
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	adapter := openai.New(&http.Client{Timeout: 5 * time.Second, Transport: catalogTransport(func(r *http.Request) (*http.Response, error) {
		copy := r.Clone(r.Context())
		copy.Host = r.URL.Host
		copy.URL.Scheme, copy.URL.Host = target.Scheme, target.Host
		return upstream.Client().Transport.RoundTrip(copy)
	})})
	store, token := fixtureAuthority(t)
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: t.TempDir(), Control: store,
		Credentials: capabilityCredentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	service := server.Server{Engine: engine, Control: store}
	host := httptest.NewServer(service.Handler())
	t.Cleanup(host.Close)
	return &capabilityFixture{engine: engine, store: store, host: host, operator: token}
}

func TestModelCatalogHTTPRefreshUsesReadAuthorityWithoutSubmissionOrBillingGrants(t *testing.T) {
	var nativeCalls atomic.Int32
	f := newCatalogHTTPFixture(t, func(w http.ResponseWriter, r *http.Request) {
		n := nativeCalls.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fixture-only" {
			t.Error("read catalog attempted a different provider operation")
		}
		body := fmt.Sprintf(`{"object":"list","data":[{"id":"fixture-%d","object":"model","unknown":true}]}`, n)
		switch r.URL.Path {
		case "/v1/models":
			if r.Host != "api.openai.com" || r.Header.Get("ChatGPT-Account-Id") != "" {
				t.Error("explicit API-key route changed")
			}
		case "/backend-api/codex/models":
			if r.Host != "chatgpt.com" || r.Header.Get("ChatGPT-Account-Id") != "fixture-account" {
				t.Error("explicit OAuth route changed")
			}
			body = `{"models":[{"slug":"subscription","default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"high"}]}]}`
		default:
			t.Error("catalog caused an unrelated native operation")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if _, err := fmt.Fprint(w, body); err != nil {
			t.Error(err)
		}
	})
	workspace := canonicalTestWorkspace(t)
	reader := f.register(t, workspace, "read")
	submitter := f.register(t, canonicalTestWorkspace(t), "submit")
	catalogPath := "/v1/models/catalog?provider=openai&auth=api-key"
	for _, path := range []string{catalogPath, "/v1/models?provider=openai&auth=api-key&model=fixture"} {
		f.call(t, "", "GET", path, nil, http.StatusUnauthorized)
		f.call(t, submitter.Token, "GET", path, nil, http.StatusForbidden)
	}
	var runtime server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &runtime); err != nil ||
		!slices.Contains(runtime.Features, server.ModelCatalogFeature) {
		t.Fatal("catalog capability missing", err)
	}
	for version := 1; version <= 2; version++ {
		var catalog provider.ModelCatalog
		data := f.call(t, reader.Token, "GET", catalogPath, nil, 200)
		if err := json.Unmarshal(data, &catalog); err != nil || len(catalog.Models) != 1 ||
			catalog.Auth != provider.APIKey || catalog.Models[0].Model != fmt.Sprintf("fixture-%d", version) ||
			catalog.Models[0].ReasoningEfforts != nil {
			t.Fatalf("HTTP catalog was stale or changed scope: %s %v", data, err)
		}
	}
	var subscription provider.ModelCatalog
	if err := json.Unmarshal(f.call(t, reader.Token, "GET", "/v1/models/catalog?provider=openai&auth=oauth", nil, 200), &subscription); err != nil ||
		len(subscription.Models) != 1 || subscription.Auth != provider.OAuth ||
		subscription.Models[0].DefaultReasoningEffort != "high" ||
		!slices.Equal(subscription.Models[0].ReasoningEfforts, []string{"high"}) {
		t.Fatal("normalized effort metadata was not delivered", err)
	}
	for _, path := range []string{"/v1/models/catalog", "/v1/models/catalog?provider=openai",
		"/v1/models/catalog?auth=oauth", "/v1/models/catalog?provider=other&auth=oauth",
		"/v1/models/catalog?provider=openai&auth=automatic"} {
		f.call(t, reader.Token, "GET", path, nil, http.StatusBadRequest)
	}
	f.call(t, reader.Token, "POST", "/v1/runs", scopedRequest(workspace, "read-is-not-submit"), 403)
	billingWorkspace := canonicalTestWorkspace(t)
	readSubmit := f.register(t, billingWorkspace, "read", "submit")
	f.call(t, readSubmit.Token, "GET", catalogPath, nil, 200)
	paid := scopedRequest(billingWorkspace, "catalog-is-not-billing")
	paid.Auth = provider.APIKey
	f.call(t, readSubmit.Token, "POST", "/v1/runs", paid, 403)
	if nativeCalls.Load() != 4 || len(f.engine.List()) != 0 {
		t.Fatal("invalid catalog input or read authority reached execution")
	}
}

func TestModelCatalogReadRevocationCancelsProviderAndReleasesAdmission(t *testing.T) {
	entered, cancelled := make(chan struct{}), make(chan struct{})
	f := newCatalogHTTPFixture(t, func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		close(cancelled)
	})
	reader := f.register(t, canonicalTestWorkspace(t), "read")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, "GET", f.host.URL+"/v1/models/catalog?provider=openai&auth=oauth", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+reader.Token)
	result := make(chan error, 1)
	go func() {
		response, err := f.host.Client().Do(request)
		if err == nil {
			data, readErr := io.ReadAll(response.Body)
			closeErr := response.Body.Close()
			if len(data) != 0 {
				result <- fmt.Errorf("revoked catalog exposed a response: %s", data)
				return
			}
			if readErr != nil {
				err = readErr
			} else {
				err = closeErr
			}
		}
		result <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("catalog did not reach provider")
	}
	f.call(t, f.operator, "DELETE", "/v1/client-sessions/"+reader.Client.ID, nil, 200)
	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal("revocation did not cancel native catalog request")
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("revoked catalog response did not settle")
	}
	if snapshot := f.engine.ModelScheduling(""); len(snapshot.Active) != 0 || len(snapshot.Waiting) != 0 {
		t.Fatalf("revoked catalog retained scheduler capacity: %+v", snapshot)
	}
	f.call(t, reader.Token, "GET", "/v1/models/catalog?provider=openai&auth=oauth", nil, 401)
}
