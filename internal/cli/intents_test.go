package cli_test

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func intentReceipt(t *testing.T, change protocol.IntentChange) string {
	t.Helper()
	input, err := json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf(`{"sequence":7,"revision":1,"time":"2026-11-08T00:00:00Z","sha256":"%x","change":%s,"native":9007199254740993}`,
		sha256.Sum256(change.Document), input)
}

func TestIntentCommandsPreserveNativeReceiptAndOriginalOnDefinitionChange(t *testing.T) {
	change := protocol.IntentChange{ID: "intent", Workspace: t.TempDir(), RequestID: "intake",
		Document: json.RawMessage(`{"version":1,"original":{"text":"Exact input","native":9007199254740993},"caller":{"kind":"human"},"future":9007199254740997}`)}
	receipt := intentReceipt(t, change)
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/intents":
			var input protocol.IntentChange
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			if input.ID != change.ID || input.Workspace != change.Workspace ||
				input.RequestID != change.RequestID || string(input.Document) != string(change.Document) {
				t.Errorf("intent mutation changed: %+v", input)
			}
			sendJSON(t, w, receipt)
		case "GET /v1/intents/intent":
			if r.URL.Query().Get("workspace") != change.Workspace || r.URL.Query().Get("revision") != "1" {
				t.Errorf("wrong pinned query: %s", r.URL)
			}
			sendJSON(t, w, receipt)
		case "GET /v1/intents":
			sendJSON(t, w, "["+receipt+"]")
		default:
			t.Errorf("unexpected intent operation: %s %s", r.Method, r.URL)
		}
	})
	body, err := json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"intent", "change", "--json", string(body)},
		{"intent", "get", "--workspace", change.Workspace, "--revision", "1", "intent"},
	} {
		output, err := h.run(bounded(t), args...)
		if err != nil {
			t.Fatal(err)
		}
		equalJSON(t, output, receipt)
	}
	output, err := h.run(bounded(t), "intent", "list", "--workspace", change.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output, "["+receipt+"]")
	var record protocol.IntentRecord
	if err := json.Unmarshal([]byte(receipt), &record); err != nil {
		t.Fatal(err)
	}
	next, err := record.WithDefinition(protocol.IntentDefinition{Objective: "Implement the requested change",
		Criteria: []protocol.IntentCriterion{{ID: "test", Text: "The focused test passes"}}})
	if err != nil {
		t.Fatal(err)
	}
	var original, updated map[string]json.RawMessage
	if err := json.Unmarshal(change.Document, &original); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(next, &updated); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"original", "caller", "future"} {
		if string(original[field]) != string(updated[field]) {
			t.Fatalf("definition update lost original member %s", field)
		}
	}
}

func TestIntentClientRejectsUnboundReceipts(t *testing.T) {
	input := protocol.IntentChange{ID: "intent", Workspace: t.TempDir(), RequestID: "intake",
		Document: json.RawMessage(`{"version":1,"original":{"text":"Exact input"},"caller":{"kind":"human"}}`)}
	valid := intentReceipt(t, input)
	for _, tc := range []struct{ name, body string }{
		{"changed document", strings.Replace(valid, "Exact input", "Altered input", 1)},
		{"changed ID", strings.Replace(valid, `"id":"intent"`, `"id":"other"`, 1)},
		{"changed request", strings.Replace(valid, `"request_id":"intake"`, `"request_id":"other"`, 1)},
		{"changed revision", strings.Replace(valid, `"revision":1`, `"revision":2`, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) { sendJSON(t, w, tc.body) })
			if _, err := client.New(h.socket).ChangeIntent(bounded(t), input); !errors.Is(err, protocol.ErrProtocol) {
				t.Fatalf("unbound intent receipt accepted: %v", err)
			}
		})
	}
}
