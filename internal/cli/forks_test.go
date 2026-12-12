package cli_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestForkSubmissionPreservesExplicitSourceAndRejectsChangedReceipts(t *testing.T) {
	for _, variant := range []string{"valid", "source", "sequence", "session", "grant", "policy"} {
		t.Run(variant, func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				var request protocol.Request
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					w.WriteHeader(500)
					return
				}
				if request.Fork == nil || *request.Fork != (protocol.ForkReference{RunID: "BASE", Sequence: 7}) ||
					request.SessionID != "" || !request.Compact || request.AllowWrite || request.AllowExec ||
					request.ApprovalPolicy != "ask" {
					t.Errorf("fork request changed: %+v", request)
				}
				session := "BRANCH"
				switch variant {
				case "source":
					request.Fork.RunID = "OTHER"
				case "sequence":
					request.Fork.Sequence++
				case "session":
					session = "BASE"
				case "grant":
					request.AllowWrite = true
				case "policy":
					request.ApprovalPolicy = "granted"
				}
				body, err := json.Marshal(struct {
					ID        string           `json:"id"`
					SessionID string           `json:"session_id"`
					State     string           `json:"state"`
					Sequence  uint64           `json:"sequence"`
					Request   protocol.Request `json:"request"`
				}{"BRANCH", session, "running", 1, request})
				if err != nil {
					t.Error(err)
					w.WriteHeader(500)
					return
				}
				sendJSON(t, w, string(body))
			})
			_, err := h.run(bounded(t), "run", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
				"--prompt", "branch", "--workspace", "/work", "--fork-run", "BASE", "--fork-sequence", "7",
				"--compact", "--approval-policy", "ask", "--allow-write=false", "--allow-exec=false", "--detach")
			if variant == "valid" && err != nil || variant != "valid" && !errors.Is(err, protocol.ErrProtocol) {
				t.Fatalf("variant %s: %v", variant, err)
			}
		})
	}
}
