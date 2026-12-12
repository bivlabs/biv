package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestModelInspectionPreservesRouteAndCompleteMetadata(t *testing.T) {
	query := protocol.ModelQuery{Provider: "anthropic", Auth: "oauth", Model: "chosen/model?x=1&other=2"}
	payload := `{"provider":"anthropic","auth":"oauth","requested_model":"chosen/model?x=1&other=2",` +
		`"model":"canonical","source":"provider-endpoint","context_window_tokens":1000000,` +
		`"max_context_window_tokens":null,"max_output_tokens":128000,"effective_input_percent":null,` +
		`"counting":"provider_estimate","capabilities":{"future":9007199254740993},` +
		`"native":{"unknown":[9007199254740993,{"opaque":"kept"}]},"future":{"value":9007199254740993}}`
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" ||
			r.URL.Query().Get("provider") != query.Provider ||
			r.URL.Query().Get("auth") != query.Auth ||
			r.URL.Query().Get("model") != query.Model || len(r.URL.Query()) != 3 {
			t.Errorf("model request changed its route: %s %s", r.Method, r.URL)
		}
		sendJSON(t, w, payload)
	})
	info, err := client.New(h.socket).Model(bounded(t), query)
	if err != nil {
		t.Fatal(err)
	}
	if info.RequestedModel != query.Model || info.Model != "canonical" ||
		info.ContextWindowTokens == nil || *info.ContextWindowTokens != 1000000 ||
		info.MaxOutputTokens == nil || *info.MaxOutputTokens != 128000 ||
		info.MaxContextWindowTokens != nil || info.EffectiveInputPercent != nil ||
		info.Counting != "provider_estimate" {
		t.Fatalf("model selection or known/unknown limits changed: %+v", info)
	}
	var output bytes.Buffer
	encoder := json.NewEncoder(&output)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(info); err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output.Bytes(), payload)
	equalJSON(t, info.Native, `{"unknown":[9007199254740993,{"opaque":"kept"}]}`)
}

func TestModelInspectionRejectsMismatchedOrInvalidMetadata(t *testing.T) {
	base := `{"provider":"anthropic","auth":"oauth","requested_model":"chosen","model":"canonical",` +
		`"source":"provider","context_window_tokens":1000,"max_context_window_tokens":2000,` +
		`"max_output_tokens":500,"effective_input_percent":90,"counting":"","native":{}}`
	for _, tc := range []struct {
		name, old, replacement string
	}{
		{"wrong provider", `"provider":"anthropic"`, `"provider":"openai"`},
		{"wrong auth", `"auth":"oauth"`, `"auth":"api-key"`},
		{"wrong requested model", `"requested_model":"chosen"`, `"requested_model":"other"`},
		{"missing requested model", `"requested_model":"chosen"`, `"requested_model":""`},
		{"missing returned model", `"model":"canonical"`, `"model":""`},
		{"missing native", `,"native":{}`, ``},
		{"zero context", `"context_window_tokens":1000`, `"context_window_tokens":0`},
		{"context beyond maximum", `"context_window_tokens":1000`, `"context_window_tokens":2001`},
		{"negative output", `"max_output_tokens":500`, `"max_output_tokens":-1`},
		{"oversized output", `"max_output_tokens":500`, `"max_output_tokens":1073741825`},
		{"invalid effective percentage", `"effective_input_percent":90`, `"effective_input_percent":101`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				sendJSON(t, w, strings.Replace(base, tc.old, tc.replacement, 1))
			})
			_, err := client.New(h.socket).Model(bounded(t), protocol.ModelQuery{
				Provider: "anthropic", Auth: "oauth", Model: "chosen",
			})
			if !errors.Is(err, protocol.ErrProtocol) {
				t.Fatalf("invalid model metadata accepted: %v", err)
			}
		})
	}
}

func TestModelInspectionDoesNotGuessUnknownLimits(t *testing.T) {
	payload := `{"provider":"openai","auth":"api-key","requested_model":"chosen","model":"chosen",` +
		`"source":"provider","context_window_tokens":null,"max_context_window_tokens":null,` +
		`"max_output_tokens":null,"effective_input_percent":null,"counting":"provider_count","native":{}}`
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		sendJSON(t, w, payload)
	})
	info, err := client.New(h.socket).Model(bounded(t), protocol.ModelQuery{
		Provider: "openai", Auth: "api-key", Model: "chosen",
	})
	if err != nil {
		t.Fatal(err)
	}
	if info.ContextWindowTokens != nil || info.MaxContextWindowTokens != nil ||
		info.MaxOutputTokens != nil || info.EffectiveInputPercent != nil {
		t.Fatalf("unknown model capacities were filled in: %+v", info)
	}
	data, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, data, payload)
}

func TestInvalidModelQueryIsRejectedBeforeTransport(t *testing.T) {
	for _, query := range []protocol.ModelQuery{
		{Provider: "unknown", Auth: "oauth", Model: "chosen"},
		{Provider: "anthropic", Auth: "unknown", Model: "chosen"},
		{Provider: "anthropic", Auth: "oauth", Model: " \t"},
		{Provider: "anthropic", Auth: "oauth", Model: strings.Repeat("m", 257)},
	} {
		t.Run(query.Provider+"/"+query.Auth+"/"+query.Model, func(t *testing.T) {
			var calls atomic.Int32
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusBadRequest)
			})
			_, err := client.New(h.socket).Model(bounded(t), query)
			if !errors.Is(err, protocol.ErrInvalid) || calls.Load() != 0 {
				t.Fatalf("invalid query reached the core: calls=%d err=%v", calls.Load(), err)
			}
		})
	}
}
