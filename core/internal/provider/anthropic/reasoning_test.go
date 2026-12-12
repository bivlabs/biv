package anthropic_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestReasoningEffortAndThinkingStayIndependentOnBothAuthPaths(t *testing.T) {
	for _, mode := range []provider.AuthMode{provider.APIKey} {
		for _, setting := range []provider.Reasoning{
			{}, {Effort: "high"}, {Effort: "max", Thinking: "adaptive"},
			{Thinking: "enabled", BudgetTokens: 1024}, {Thinking: "disabled"}, {Thinking: "between_tools"},
		} {
			t.Run(fmt.Sprint(mode, setting), func(t *testing.T) {
				in := input(mode)
				in.MaxTokens, in.Reasoning = 4096, setting
				native := json.RawMessage(`{"type":"thinking","thinking":"retained","signature":"opaque","future":9007199254740993}`)
				in.Messages = append(in.Messages, provider.Message{Role: provider.Assistant,
					Native: &provider.NativeState{Provider: provider.Anthropic, Blocks: []json.RawMessage{native}}},
					provider.Message{Role: provider.User, Content: "continue"})
				client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
					var body struct {
						Output   *struct{ Effort string } `json:"output_config"`
						Thinking *struct {
							Type   string `json:"type"`
							Budget int    `json:"budget_tokens"`
						} `json:"thinking"`
						Messages []struct{ Content []json.RawMessage } `json:"messages"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
						return
					}
					if setting.Effort == "" && body.Output != nil ||
						setting.Effort != "" && (body.Output == nil || body.Output.Effort != setting.Effort) ||
						setting.Thinking == "" && body.Thinking != nil ||
						setting.Thinking != "" && (body.Thinking == nil || body.Thinking.Type != setting.Thinking || body.Thinking.Budget != setting.BudgetTokens) ||
						len(body.Messages) != 3 || string(body.Messages[1].Content[0]) != string(native) {
						t.Errorf("effort, thinking or signed block changed: %+v", body)
					}
					events(t, w, start, end, stop)
				})
				if _, err := client.Complete(t.Context(), in, nil); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestReasoningMetadataUsesPerTypeAcceptance(t *testing.T) {
	for _, tc := range []struct {
		caps              string
		efforts, thinking []string
	}{
		{`{}`, nil, nil},
		{`{"effort":{"supported":false},"thinking":{"supported":false,"types":{"disabled":{"supported":true},"enabled":{"supported":false}}}}`,
			[]string{}, []string{"disabled"}},
		{`{"effort":{"supported":true,"low":{"supported":true},"high":{"supported":true},"max":{"supported":false}},"thinking":{"types":{"adaptive":{"supported":true},"enabled":{"supported":false}}}}`,
			[]string{"low", "high"}, []string{"adaptive"}},
	} {
		body := `{"id":"fixture","type":"model","capabilities":` + tc.caps + `,"future":9007199254740993}`
		client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
			if _, err := fmt.Fprint(w, body); err != nil {
				t.Error(err)
			}
		})
		info, err := client.DescribeModel(t.Context(), "fixture", input(provider.APIKey).Credential)
		if err != nil || !slices.Equal(info.ReasoningEfforts, tc.efforts) ||
			(info.ReasoningEfforts == nil) != (tc.efforts == nil) ||
			!slices.Equal(info.ThinkingTypes, tc.thinking) ||
			(info.ThinkingTypes == nil) != (tc.thinking == nil) || string(info.Native) != body {
			t.Fatalf("support evidence or raw metadata changed: %+v %v", info, err)
		}
	}
}
