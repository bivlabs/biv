package anthropic_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/anthropic"
)

func catalogClient(t *testing.T, handler http.HandlerFunc) *anthropic.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return anthropic.New(&http.Client{Timeout: 5 * time.Second,
		Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Scheme != "https" || r.URL.Host != "api.anthropic.com" || r.URL.Path != "/v1/models" {
				return nil, fmt.Errorf("unexpected catalog destination")
			}
			copy := r.Clone(r.Context())
			copy.URL.Scheme, copy.URL.Host = target.Scheme, target.Host
			return server.Client().Transport.RoundTrip(copy)
		})})
}

func TestModelCatalogRefreshesAllPagesUnderTheSelectedCredential(t *testing.T) {
	for _, mode := range []provider.AuthMode{provider.APIKey} {
		t.Run(string(mode), func(t *testing.T) {
			var calls atomic.Int32
			client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				version := (n + 1) / 2
				if r.Method != http.MethodGet || r.Header.Get("Anthropic-Version") == "" {
					t.Error("catalog changed model listing protocol")
				}
				if r.Header.Get("X-Api-Key") != "fixture-access" || r.Header.Get("Authorization") != "" || r.URL.Query().Has("beta") {
					t.Error("API-key page switched authentication")
				}
				body := fmt.Sprintf(`{"data":[{"id":"first-%d","type":"model","display_name":"First","description":"Advertised","max_input_tokens":200000,"max_tokens":64000,"capabilities":{"effort":{"high":{"supported":true},"low":{"supported":false}},"thinking":{"types":{"adaptive":{"supported":true},"disabled":{"supported":true}}},"future":{"value":7}},"future_record":true}],"has_more":true,"first_id":"first-%d","last_id":"first-%d","future_page":1}`, version, version, version)
				if n%2 == 0 {
					if r.URL.Query().Get("after_id") != fmt.Sprintf("first-%d", version) {
						t.Error("next page did not use the advertised cursor")
					}
					body = fmt.Sprintf(`{"data":[{"id":"last-%d","type":"model","capabilities":{"effort":{"supported":false}}}],"has_more":false,"first_id":"last-%d","last_id":"last-%d","future_page":2}`, version, version, version)
				} else if r.URL.Query().Has("after_id") {
					t.Error("fresh lookup reused a stale page cursor")
				}
				if _, err := fmt.Fprint(w, body); err != nil {
					t.Error(err)
				}
			})
			for version := 1; version <= 2; version++ {
				catalog, err := client.ModelCatalog(t.Context(), input(mode).Credential)
				if err != nil || len(catalog.Models) != 2 || catalog.Provider != provider.Anthropic ||
					catalog.Auth != mode || catalog.Source != "anthropic.models.list" {
					t.Fatalf("catalog pages or scope lost: %+v %v", catalog, err)
				}
				first, last := catalog.Models[0], catalog.Models[1]
				if first.Model != fmt.Sprintf("first-%d", version) || last.Model != fmt.Sprintf("last-%d", version) ||
					first.RequestedModel != first.Model || first.Auth != mode || first.Source != catalog.Source ||
					first.DisplayName != "First" || first.Description != "Advertised" ||
					first.ContextWindowTokens == nil || *first.ContextWindowTokens != 200000 ||
					first.MaxOutputTokens == nil || *first.MaxOutputTokens != 64000 ||
					!reflect.DeepEqual(first.ReasoningEfforts, []string{"high"}) ||
					!reflect.DeepEqual(first.ThinkingTypes, []string{"adaptive", "disabled"}) ||
					last.ReasoningEfforts == nil || len(last.ReasoningEfforts) != 0 || last.ThinkingTypes != nil {
					t.Fatalf("advertised metadata or fresh identity lost: %+v", catalog.Models)
				}
				var pages []json.RawMessage
				if json.Unmarshal(catalog.Native, &pages) != nil || len(pages) != 2 ||
					!strings.Contains(string(pages[0]), `"future_page":1`) ||
					!strings.Contains(string(pages[1]), `"future_page":2`) ||
					!strings.Contains(string(first.Native), `"future_record":true`) ||
					!strings.Contains(string(first.Capabilities), `"future":{"value":7}`) {
					t.Fatal("native pages, records, or unknown capabilities lost")
				}
			}
			if calls.Load() != 4 {
				t.Fatal("catalog reused cached pages or retrieved models individually")
			}
		})
	}
}

func TestModelCatalogRejectsIncompleteOrInconsistentPages(t *testing.T) {
	for _, test := range []struct {
		name  string
		pages []string
	}{
		{"cross route", []string{`{"object":"list","data":[]}`}},
		{"null data", []string{`{"data":null,"has_more":false}`}},
		{"missing pagination", []string{`{"data":[]}`}},
		{"null pagination", []string{`{"data":[],"has_more":null}`}},
		{"wrong model type", []string{`{"data":[{"id":"a","object":"model"}],"has_more":false}`}},
		{"blank identity", []string{`{"data":[{"id":" ","type":"model"}],"has_more":false}`}},
		{"invalid capacity", []string{`{"data":[{"id":"a","type":"model","max_tokens":-1}],"has_more":false}`}},
		{"duplicate within page", []string{`{"data":[{"id":"a","type":"model"},{"id":"a","type":"model","display_name":"Other"}],"has_more":false}`}},
		{"empty progressing page", []string{`{"data":[],"has_more":true,"last_id":"a"}`}},
		{"missing cursor", []string{`{"data":[{"id":"a","type":"model"}],"has_more":true}`}},
		{"inconsistent cursor", []string{`{"data":[{"id":"a","type":"model"}],"has_more":true,"last_id":"b"}`}},
		{"inconsistent first id", []string{`{"data":[{"id":"a","type":"model"}],"has_more":false,"first_id":"b"}`}},
		{"duplicate across pages", []string{
			`{"data":[{"id":"a","type":"model"}],"has_more":true,"last_id":"a"}`,
			`{"data":[{"id":"a","type":"model"}],"has_more":false,"last_id":"a"}`,
		}},
		{"nonprogressing cursor", []string{
			`{"data":[{"id":"a","type":"model"}],"has_more":true,"last_id":"a"}`,
			`{"data":[{"id":"b","type":"model"}],"has_more":true,"last_id":"a"}`,
		}},
		{"malformed second page", []string{
			`{"data":[{"id":"a","type":"model"}],"has_more":true,"last_id":"a"}`, `{"data":`,
		}},
		{"aggregate size", []string{
			`{"data":[{"id":"a","type":"model"}],"has_more":true,"last_id":"a","padding":"` + strings.Repeat("x", 2<<20) + `"}`,
			`{"data":[{"id":"b","type":"model"}],"has_more":false,"last_id":"b","padding":"` + strings.Repeat("x", 2<<20) + `"}`,
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
				index := int(calls.Add(1)) - 1
				if index >= len(test.pages) {
					t.Error("invalid page caused an extra request")
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				if _, err := fmt.Fprint(w, test.pages[index]); err != nil {
					t.Error(err)
				}
			})
			catalog, err := client.ModelCatalog(t.Context(), input(provider.APIKey).Credential)
			if err == nil || catalog.Models != nil || len(catalog.Native) != 0 {
				t.Fatalf("incomplete observation became a catalog: %+v %v", catalog, err)
			}
		})
	}
}

func TestModelCatalogCancellationReachesLaterPages(t *testing.T) {
	entered, cancelled := make(chan struct{}), make(chan struct{})
	client := catalogClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("after_id") == "" {
			if _, err := fmt.Fprint(w, `{"data":[{"id":"a","type":"model"}],"has_more":true,"last_id":"a"}`); err != nil {
				t.Error(err)
			}
			return
		}
		close(entered)
		<-r.Context().Done()
		close(cancelled)
	})
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		catalog, err := client.ModelCatalog(callCtx, input(provider.APIKey).Credential)
		if catalog.Models != nil {
			result <- errors.New("cancelled pagination returned a partial catalog")
			return
		}
		result <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("catalog did not request its second page")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel changed error: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("paginated request did not cancel")
	}
	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal("second page retained cancelled context")
	}
}
