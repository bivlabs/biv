package cli_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
)

func TestCLIMemoryCASProjectionSearchHistoryAndRetraction(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Instructions string `json:"instructions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !strings.Contains(body.Instructions, "cli-memory-sentinel-7") {
			http.Error(w, "missing memory projection", http.StatusBadRequest)
			return
		}
		send(t, w, `{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"memory-present"}]}]}}`)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	data, err := h.run(ctx, "memory", "put", "--request-id", "create", "--content", "cli-memory-sentinel-7", "note")
	if err != nil {
		t.Fatal(err)
	}
	var entry memory.Entry
	if err := json.Unmarshal(data, &entry); err != nil || entry.Origin.Kind != "operator" || entry.Revision != 1 {
		t.Fatalf("operator receipt: %+v %v", entry, err)
	}
	if _, err := h.run(ctx, "memory", "put", "--request-id", "conflict", "--content", "stale", "note"); err == nil {
		t.Fatal("CLI silently overwrote an existing revision")
	}
	if _, err := h.run(ctx, "run", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
		"--workspace", t.TempDir(), "--prompt", "recall", "--mode", "plan", "--memory", "user", "--max-turns", "1"); err != nil {
		t.Fatal(err)
	}
	data, err = h.run(ctx, "memory", "search", "--query", "SENTINEL")
	var snapshot memory.Snapshot
	if err != nil || json.Unmarshal(data, &snapshot) != nil || len(snapshot.Entries) != 1 {
		t.Fatalf("CLI search: %s %v", data, err)
	}
	if _, err := h.run(ctx, "memory", "retract", "--request-id", "remove", "--expected-revision", "1", "note"); err != nil {
		t.Fatal(err)
	}
	data, err = h.run(ctx, "memory", "get", "note")
	if err != nil || json.Unmarshal(data, &entry) != nil || !entry.Retracted || entry.Revision != 2 {
		t.Fatalf("CLI tombstone: %s %v", data, err)
	}
	data, err = h.run(ctx, "memory", "history", "note")
	var history []memory.Record
	if err != nil || json.Unmarshal(data, &history) != nil || len(history) != 2 || history[0].Change.Content != "cli-memory-sentinel-7" {
		t.Fatalf("CLI history lost source: %s %v", data, err)
	}
	data, err = h.run(ctx, "memory", "list")
	if err != nil || json.Unmarshal(data, &snapshot) != nil || len(snapshot.Entries) != 0 {
		t.Fatalf("retracted note stayed projected: %s %v", data, err)
	}
}
