package openai_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestReasoningSettingsPreserveNativeResponsesOnBothAuthPaths(t *testing.T) {
	for _, mode := range []provider.AuthMode{provider.APIKey, provider.OAuth} {
		for _, effort := range []string{"", "high", "future-effort"} {
			t.Run(string(mode)+"/"+effort, func(t *testing.T) {
				in := input(mode)
				in.Reasoning.Effort = effort
				native := json.RawMessage(`{"type":"reasoning","encrypted_content":"opaque","future":{"integer":9007199254740993}}`)
				in.Messages = append(in.Messages, provider.Message{Role: provider.Assistant,
					Native: &provider.NativeState{Provider: provider.OpenAI, Blocks: []json.RawMessage{native}}},
					provider.Message{Role: provider.User, Content: "continue"})
				client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
					var body struct {
						Reasoning *struct{ Effort string } `json:"reasoning"`
						Input     []json.RawMessage        `json:"input"`
						Include   []string                 `json:"include"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
						return
					}
					if effort == "" && body.Reasoning != nil ||
						effort != "" && (body.Reasoning == nil || body.Reasoning.Effort != effort) ||
						!slices.Contains(body.Include, "reasoning.encrypted_content") ||
						len(body.Input) != 3 || string(body.Input[1]) != string(native) {
						t.Errorf("reasoning or native state changed: %+v", body)
					}
					sendEvents(t, w, emptyComplete)
				})
				if _, err := client.Complete(t.Context(), in, nil); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestReasoningCatalogKeepsUnknownSeparateFromEmptyAndCustom(t *testing.T) {
	for _, tc := range []struct {
		field string
		want  []string
	}{
		{"", nil},
		{`,"supported_reasoning_levels":[]`, []string{}},
		{`,"supported_reasoning_levels":[{"effort":"low"},{"effort":"future-effort"}]`, []string{"low", "future-effort"}},
	} {
		body := `{"models":[{"slug":"fixture-model"` + tc.field + `}]}`
		client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
			if _, err := fmt.Fprint(w, body); err != nil {
				t.Error(err)
			}
		})
		info, err := client.DescribeModel(t.Context(), "fixture-model", input(provider.OAuth).Credential)
		if err != nil || !slices.Equal(info.ReasoningEfforts, tc.want) ||
			(info.ReasoningEfforts == nil) != (tc.want == nil) || string(info.Native) != body {
			t.Fatalf("advertised support or raw catalog changed: %+v %v", info, err)
		}
	}
}
