package anthropic_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCompactPreservesSignedBlockAndCountsIterations(t *testing.T) {
	block := `{"type":"compaction","content":"summary","signature":"opaque","native_future":{"x":7}}`
	for _, mode := range []provider.AuthMode{provider.APIKey} {
		t.Run(string(mode), func(t *testing.T) {
			calls := 0
			client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if !strings.Contains(r.Header.Get("Anthropic-Beta"), "compact-2026-09-04") {
					t.Error("compaction beta missing on request or continuation")
				}
				if r.Header.Get("X-Api-Key") != "fixture-access" || r.Header.Get("Authorization") != "" {
					t.Error("API-key compaction route changed")
				}
				var body struct {
					Tools      json.RawMessage `json:"tools"`
					Stream     bool            `json:"stream"`
					Compaction *struct {
						Type string `json:"type"`
					} `json:"compaction"`
					Messages []struct {
						Content []json.RawMessage `json:"content"`
					} `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if calls == 1 {
					if strings.Contains(string(body.Tools), provider.WorkDispositionName) {
						t.Error("compaction offered a work disposition")
					}
					if body.Stream || body.Compaction == nil || body.Compaction.Type != "summarize" {
						t.Error("not an on-demand summary request")
					}
					if _, err := fmt.Fprintf(w, `{"role":"assistant","stop_reason":"compaction","content":[%s],"usage":{"input_tokens":0,"output_tokens":0,"iterations":[{"type":"compaction","input_tokens":10,"output_tokens":3,"cache_read_input_tokens":5,"cache_creation_input_tokens":0},{"type":"compaction","input_tokens":20,"output_tokens":2,"cache_read_input_tokens":0,"cache_creation_input_tokens":4}]}}`, block); err != nil {
						t.Error(err)
					}
				} else {
					if !body.Stream || body.Compaction != nil || len(body.Messages) != 2 ||
						len(body.Messages[0].Content) != 1 || string(body.Messages[0].Content[0]) != block {
						t.Error("signed block was changed, misplaced or accompanied by original history")
					}
					events(t, w, start, textStart, textDelta, blockStop, end, stop)
				}
			})
			in := input(mode)
			in.WorkDisposition = true
			compacted, err := client.Compact(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}
			u := compacted.Usage
			if u.InputTokens != 30 || u.OutputTokens != 5 || u.CacheReadTokens != 5 || u.CacheWriteTokens != 4 ||
				u.Normalized == nil || u.Normalized.TotalInputTokens == nil || *u.Normalized.TotalInputTokens != 39 {
				t.Fatalf("iterations double-counted or replaced by reply zeros: %+v", u)
			}
			in.Messages = append(compacted.Messages, provider.Message{Role: provider.User, Content: "continue"})
			turn, err := client.Complete(t.Context(), in, nil)
			if err != nil || turn.Text != "Hello" || calls != 2 {
				t.Fatalf("continuation failed: %+v %v calls=%d", turn, err, calls)
			}
		})
	}
}

func TestCompactRefusesMissingSummaryButKeepsItsUsage(t *testing.T) {
	for _, body := range []string{
		`{"role":"assistant","stop_reason":"max_tokens","content":[],"usage":{"iterations":[{"input_tokens":10,"output_tokens":4}]}}`,
		`{"role":"assistant","stop_reason":"compaction","content":[{"type":"compaction","content":"summary"}],"usage":{"iterations":[{"input_tokens":10,"output_tokens":4}]}}`,
	} {
		client := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
			if _, err := fmt.Fprint(w, body); err != nil {
				t.Error(err)
			}
		})
		result, err := client.Compact(t.Context(), input(provider.APIKey))
		if !errors.Is(err, provider.ErrCompaction) || len(result.Messages) != 0 ||
			result.Usage.InputTokens != 10 || result.Usage.OutputTokens != 4 {
			t.Fatalf("missing summary became success or lost usage: %+v %v", result, err)
		}
	}
}

func TestNativeStateFailuresExposeOnlyFixedDiagnosticCategories(t *testing.T) {
	for _, test := range []struct {
		body string
		want string
	}{
		{`{"error":{"message":"fixture-secret","details":{"error_code":"compaction_signature_invalid"}}}`, "compaction_signature_invalid"},
		{`{"error":{"message":"invalid tool_result fixture-secret","details":{"error_code":"fixture-secret"}}}`, "invalid tool_result"},
	} {
		client := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			if _, err := fmt.Fprint(w, test.body); err != nil {
				t.Error(err)
			}
		})
		_, err := client.Complete(t.Context(), input(provider.APIKey), nil)
		if err == nil || !strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), "fixture-secret") {
			t.Fatalf("unsafe or missing native-state diagnostic: %v", err)
		}
	}
}
