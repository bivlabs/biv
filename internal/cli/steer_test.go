package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestSteerSubmitsBoundedInputAndPreservesCompleteAdmissionReceipt(t *testing.T) {
	for _, stdin := range []bool{false, true} {
		t.Run(fmt.Sprint(stdin), func(t *testing.T) {
			receipt := `{"run_id":"active_1","request_id":"update_2","sequence":7,` +
				`"future":{"integer":9007199254740993,"native":"<signature>"}}`
			received := make(chan map[string]json.RawMessage, 1)
			var calls atomic.Int32
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodPost || r.URL.Path != "/v1/runs/active_1/instructions" {
					t.Errorf("unexpected steering request: %s %s", r.Method, r.URL)
				}
				var input map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					t.Error(err)
				}
				received <- input
				w.WriteHeader(http.StatusAccepted)
				sendJSON(t, w, receipt)
			})
			args := []string{"steer", "--request-id", "update_2"}
			text := "additional requirement"
			if stdin {
				args, text = append(args, "--stdin"), "stdin task"
			} else {
				args = append(args, "--text", text)
			}
			output, err := h.run(bounded(t), append(args, "active_1")...)
			if err != nil {
				t.Fatal(err)
			}
			equalJSON(t, output, `{"state":"delivered",`+receipt[1:])
			input := <-received
			encoded, err := json.Marshal(text)
			if err != nil {
				t.Fatal(err)
			}
			if len(input) != 2 || string(input["request_id"]) != `"update_2"` ||
				string(input["text"]) != string(encoded) || calls.Load() != 1 {
				t.Fatalf("instruction changed or performed unrelated operations: %v, calls=%d", input, calls.Load())
			}
		})
	}
}

func TestSteerRejectsOversizedInputBeforeContactingRuntime(t *testing.T) {
	var calls atomic.Int32
	h := newHarness(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	output, err := h.run(bounded(t), "steer", "--text", strings.Repeat("x", (64<<10)+1), "run_1")
	if !errors.Is(err, protocol.ErrInvalid) || len(output) != 0 || calls.Load() != 0 {
		t.Fatalf("oversized input escaped: %v, output=%s, calls=%d", err, output, calls.Load())
	}
}

func TestSteerRejectsMismatchedOrInvalidReceipts(t *testing.T) {
	for _, receipt := range []string{
		`{"run_id":"other","request_id":"update_1","sequence":1}`,
		`{"run_id":"run_1","request_id":"other","sequence":1}`,
		`{"run_id":"run_1","request_id":"update_1","sequence":0}`,
		`{"run_id":"run_1","request_id":"update_1"}`,
	} {
		t.Run(receipt, func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, _ *http.Request) {
				sendJSON(t, w, receipt)
			})
			output, err := h.run(bounded(t), "steer", "--request-id", "update_1", "--text", "update", "run_1")
			if !errors.Is(err, protocol.ErrProtocol) || len(output) != 0 {
				t.Fatalf("invalid admission was published: %v %s", err, output)
			}
		})
	}
}

func TestSteerSaysWhyAMessageWasNotTaken(t *testing.T) {
	for state, want := range map[string]string{
		"completed": "not_taken", "failed": "not_taken", "cancelled": "not_taken", "interrupted": "not_taken",
		"needs_answer": "not_now", "answer_ready": "not_now", "running": "",
	} {
		t.Run(state, func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/v1/runs/run_1" {
					sendJSON(t, w, fmt.Sprintf(`{"id":"run_1","state":%q,"sequence":8}`, state))
					return
				}
				w.WriteHeader(http.StatusConflict)
				sendJSON(t, w, `{"error":"run is no longer accepting instructions"}`)
			})
			output, err := h.run(bounded(t), "steer", "--request-id", "late", "--text", "update", "run_1")
			var failure *client.HTTPError
			if !errors.As(err, &failure) || failure.Status != http.StatusConflict {
				t.Fatalf("refusal no longer fails: %v", err)
			}
			var got map[string]string
			if want == "" {
				if len(output) != 0 {
					t.Fatalf("running work printed %s", output)
				}
				return
			}
			if json.Unmarshal(output, &got) != nil || len(got) != 3 || got["state"] != want || got["run_id"] != "run_1" || got["request_id"] != "late" {
				t.Fatalf("printed %s, want state %s", output, want)
			}
		})
	}
}

func TestSteerReportsRuntimeConflictWithoutClaimingAdmission(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		sendJSON(t, w, `{"error":"run is no longer accepting instructions"}`)
	})
	output, err := h.run(bounded(t), "steer", "--request-id", "late", "--text", "update", "run_1")
	var failure *client.HTTPError
	if !errors.As(err, &failure) || failure.Status != http.StatusConflict || len(output) != 0 {
		t.Fatalf("rejected instruction appeared accepted: %v %s", err, output)
	}
}
