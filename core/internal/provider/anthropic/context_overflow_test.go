package anthropic_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestAPromptAboveTheModelWindowIsAContextOverflow(t *testing.T) {
	client := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		if err := json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]string{
			"type": "invalid_request_error", "message": "prompt is too long: 210000 tokens > 200000 maximum fixture-secret"}}); err != nil {
			t.Error(err)
		}
	})
	_, err := client.Complete(t.Context(), input(provider.APIKey), nil)
	if failure := provider.Classify(err); failure.Category != "context_overflow" || failure.Code != "context_length_exceeded" ||
		strings.Contains(err.Error(), "fixture-secret") {
		t.Fatalf("an oversized prompt was not a context overflow: %+v %v", failure, err)
	}
}
