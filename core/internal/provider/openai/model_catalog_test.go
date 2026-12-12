package openai_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/openai"
)

func TestModelCatalogRefreshesTheExplicitCredentialRoute(t *testing.T) {
	for _, mode := range []provider.AuthMode{provider.APIKey, provider.OAuth} {
		t.Run(string(mode), func(t *testing.T) {
			var requests atomic.Int32
			client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
				version := requests.Add(1)
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic-access" {
					t.Error("catalog request lost its credential or method")
				}
				body := fmt.Sprintf(`{"object":"list","data":[{"id":"fixture-%d","object":"model","context_window":999,"supported_reasoning_levels":[{"effort":"high"}],"future":true}],"future_envelope":true}`, version)
				if mode == provider.OAuth {
					if r.Host != "chatgpt.com" || r.URL.Path != "/backend-api/codex/models" ||
						r.URL.Query().Get("client_version") != "99.99.99" || r.Header.Get("ChatGPT-Account-Id") != "fixture-account" ||
						r.Header.Get("originator") != "biv" {
						t.Error("OAuth catalog changed route or headers")
					}
					body = fmt.Sprintf(`{"models":[{"slug":"fixture-%d","display_name":"Fixture","description":"Live model","default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}],"priority":0,"visibility":"list","context_window":200000,"max_context_window":400000,"effective_context_window_percent":95,"future":true},{"slug":"hidden","visibility":"hide","supported_reasoning_levels":[]},{"slug":"unknown"}],"future_envelope":true}`, version)
				} else if r.Host != "api.openai.com" || r.URL.Path != "/v1/models" || r.Header.Get("ChatGPT-Account-Id") != "" {
					t.Error("API-key catalog used subscription routing")
				}
				if _, err := fmt.Fprint(w, body); err != nil {
					t.Error(err)
				}
			})
			for version := 1; version <= 2; version++ {
				catalog, err := client.ModelCatalog(t.Context(), input(mode).Credential)
				if err != nil {
					t.Fatal(err)
				}
				wantCount, source := 1, "openai.models.list"
				if mode == provider.OAuth {
					wantCount, source = 3, "openai.codex.models"
				}
				if len(catalog.Models) != wantCount || catalog.Provider != provider.OpenAI || catalog.Auth != mode || catalog.Source != source {
					t.Fatalf("catalog scope lost: %+v", catalog)
				}
				info := catalog.Models[0]
				if info.Model != fmt.Sprintf("fixture-%d", version) || info.RequestedModel != info.Model ||
					info.Provider != catalog.Provider || info.Auth != mode || info.Source != source ||
					!strings.Contains(string(info.Native), `"future":true`) ||
					!strings.Contains(string(catalog.Native), `"future_envelope":true`) {
					t.Fatalf("fresh identity or native provenance lost: %+v", catalog)
				}
				if mode == provider.APIKey {
					if info.ContextWindowTokens != nil || info.MaxOutputTokens != nil || info.ReasoningEfforts != nil {
						t.Fatal("public catalog guessed capacity or effort")
					}
					continue
				}
				if info.DisplayName != "Fixture" || info.Description != "Live model" || info.DefaultReasoningEffort != "high" ||
					info.Priority == nil || *info.Priority != 0 || info.Visibility != "list" ||
					!reflect.DeepEqual(info.ReasoningEfforts, []string{"low", "high"}) ||
					info.ContextWindowTokens == nil || *info.ContextWindowTokens != 200000 ||
					info.MaxContextWindowTokens == nil || *info.MaxContextWindowTokens != 400000 ||
					info.EffectiveInputPercent == nil || *info.EffectiveInputPercent != 95 {
					t.Fatalf("advertised model choices lost: %+v", info)
				}
				if catalog.Models[1].Visibility != "hide" || catalog.Models[1].ReasoningEfforts == nil ||
					len(catalog.Models[1].ReasoningEfforts) != 0 || catalog.Models[2].ReasoningEfforts != nil ||
					catalog.Models[2].Priority != nil {
					t.Fatal("hidden entries, supported-empty, unknown, or missing priority collapsed")
				}
			}
			if requests.Load() != 2 {
				t.Fatal("catalog did not perform exactly one fresh lookup per call")
			}
		})
	}
}

func TestModelCatalogRejectsMalformedAndCrossRouteResponses(t *testing.T) {
	for _, test := range []struct {
		name string
		mode provider.AuthMode
		body string
	}{
		{"OAuth public envelope", provider.OAuth, `{"object":"list","data":[]}`},
		{"OAuth null list", provider.OAuth, `{"models":null}`},
		{"OAuth wrong list type", provider.OAuth, `{"models":{}}`},
		{"OAuth missing identity", provider.OAuth, `{"models":[{"id":"fixture"}]}`},
		{"OAuth duplicate identity", provider.OAuth, `{"models":[{"slug":"same"},{"slug":"same","visibility":"hide"}]}`},
		{"OAuth blank identity", provider.OAuth, `{"models":[{"slug":" "}]}`},
		{"OAuth invalid effort", provider.OAuth, `{"models":[{"slug":"fixture","supported_reasoning_levels":[{"effort":""}]}]}`},
		{"OAuth invalid capacity", provider.OAuth, `{"models":[{"slug":"fixture","context_window":0}]}`},
		{"public OAuth envelope", provider.APIKey, `{"models":[]}`},
		{"public null list", provider.APIKey, `{"object":"list","data":null}`},
		{"public wrong record type", provider.APIKey, `{"object":"list","data":[{"id":"fixture","object":"other"}]}`},
		{"public missing identity", provider.APIKey, `{"object":"list","data":[{"object":"model"}]}`},
		{"public duplicate identity", provider.APIKey, `{"object":"list","data":[{"object":"model","id":"same"},{"object":"model","id":"same"}]}`},
		{"trailing payload", provider.APIKey, `{"object":"list","data":[]} {}`},
		{"oversized response", provider.APIKey, `{"object":"list","data":[],"padding":"` + strings.Repeat("x", 4<<20) + `"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
				if _, err := fmt.Fprint(w, test.body); err != nil {
					t.Error(err)
				}
			})
			catalog, err := client.ModelCatalog(t.Context(), input(test.mode).Credential)
			if err == nil || catalog.Models != nil || len(catalog.Native) != 0 {
				t.Fatalf("invalid response became a successful or partial catalog: %+v %v", catalog, err)
			}
		})
	}
}

func TestModelCatalogEmptyListsAreKnownEmpty(t *testing.T) {
	for _, mode := range []provider.AuthMode{provider.APIKey, provider.OAuth} {
		t.Run(string(mode), func(t *testing.T) {
			client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
				body := `{"object":"list","data":[]}`
				if mode == provider.OAuth {
					body = `{"models":[]}`
				}
				if _, err := fmt.Fprint(w, body); err != nil {
					t.Error(err)
				}
			})
			catalog, err := client.ModelCatalog(t.Context(), input(mode).Credential)
			if err != nil || catalog.Models == nil || len(catalog.Models) != 0 {
				t.Fatalf("empty catalog collapsed into unknown: %+v %v", catalog, err)
			}
		})
	}
}

func TestSubscriptionInspectionRetainsCatalogMetadataAndOnlyItsOwnEntry(t *testing.T) {
	selected := `{"slug":"fixture-model","display_name":"Fixture","description":"Description","default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"high"}],"visibility":"hide","priority":4,"future":{"kept":true}}`
	other := `{"slug":"other-model","display_name":"Other","padding":"` + strings.Repeat("x", 4096) + `"}`
	body := `{"unknown":42,"models":[` + other + `,` + selected + `],"etag":"fixture"}`
	envelope := `{"unknown":42,"models":[` + selected + `],"etag":"fixture"}`
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
		if _, err := fmt.Fprint(w, body); err != nil {
			t.Error(err)
		}
	})
	info, err := client.DescribeModel(t.Context(), "fixture-model", input(provider.OAuth).Credential)
	if err != nil || info.DisplayName != "Fixture" || info.Description != "Description" ||
		info.DefaultReasoningEffort != "high" || info.Visibility != "hide" || info.Priority == nil || *info.Priority != 4 ||
		!reflect.DeepEqual(info.ReasoningEfforts, []string{"high"}) || string(info.Native) != envelope ||
		!json.Valid(info.Capabilities) {
		t.Fatalf("inspection lost additive metadata, kept other models or lost envelope fields: %+v %v", info, err)
	}
	if catalog, err := client.ModelCatalog(t.Context(), input(provider.OAuth).Credential); err != nil || string(catalog.Native) != body {
		t.Fatalf("the catalog itself no longer keeps the whole response: %v", err)
	}
	if _, err := client.DescribeModel(t.Context(), "absent", input(provider.OAuth).Credential); !errors.Is(err, provider.ErrInvalidInput) {
		t.Fatalf("missing subscription model changed error: %v", err)
	}
}

func TestModelCatalogCancellationReachesTheNativeRequest(t *testing.T) {
	entered, cancelled := make(chan struct{}), make(chan struct{})
	client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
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
		_, err := client.ModelCatalog(callCtx, input(provider.OAuth).Credential)
		result <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("catalog did not enter native request")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel changed error: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("catalog did not cancel")
	}
	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal("native request retained cancelled context")
	}
}

var _ provider.ModelCataloger = (*openai.Client)(nil)
