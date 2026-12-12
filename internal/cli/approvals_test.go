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

func approvalWire() (string, string, string) {
	call := `{"id":"call","name":"write_file","arguments":{"path":"file.txt","content":"한글"},"native":9007199254740993}`
	bound := `{"workspace":"/work","tool_call":` + call + `}`
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(bound)))
	event := fmt.Sprintf(`{"run_id":"R1","sequence":3,"kind":"approval_requested","approval":{"id":"A1","workspace":"/work","tool_call":%s,"sha256":%q},"future":{"n":9007199254740995}}`, call, hash)
	view := `{"id":"A1","run_id":"R1","state":"pending","requested":` + event + `,"future":9007199254740997}`
	return hash, event, view
}

func TestApprovalCommandsBindExactActionAndKeepOriginalEvents(t *testing.T) {
	hash, _, view := approvalWire()
	receipt := fmt.Sprintf(`{"run_id":"R1","sequence":4,"kind":"approval_decided","approval_decision":{"request_id":"decision","approval_id":"A1","requested_sequence":3,"sha256":%q,"decision":"deny"},"future":9007199254740999}`, hash)
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/runs/R1/approvals" {
			t.Errorf("wrong target: %s", r.URL)
		}
		if r.Method == "GET" {
			sendJSON(t, w, "["+view+"]")
			return
		}
		var decision protocol.ApprovalDecision
		if err := json.NewDecoder(r.Body).Decode(&decision); err != nil ||
			decision != (protocol.ApprovalDecision{RequestID: "decision", ApprovalID: "A1",
				RequestedSequence: 3, SHA256: hash, Decision: "deny"}) {
			t.Errorf("decision changed: %+v %v", decision, err)
		}
		sendJSON(t, w, receipt)
	})
	output, err := h.run(bounded(t), "approvals", "list", "R1")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output, "["+view+"]")
	output, err = h.run(bounded(t), "approvals", "decide", "--request-id", "decision", "--approval", "A1",
		"--sequence", "3", "--sha256", hash, "--decision", "deny", "R1")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output, receipt)
}

func TestApprovalClientRejectsChangedActionOrDecision(t *testing.T) {
	hash, _, view := approvalWire()
	for _, tc := range []struct {
		name, body string
		decide     bool
	}{
		{"changed action", "[" + strings.Replace(view, "file.txt", "different.txt", 1) + "]", false},
		{"another run", "[" + strings.ReplaceAll(view, `"R1"`, `"R2"`) + "]", false},
		{"invented decision", "[" + strings.Replace(view, `"pending"`, `"approved"`, 1) + "]", false},
		{"changed decision", fmt.Sprintf(`{"run_id":"R1","sequence":4,"kind":"approval_decided","approval_decision":{"request_id":"decision","approval_id":"A1","requested_sequence":3,"sha256":%q,"decision":"approve"}}`, hash), true},
		{"wrong sequence", fmt.Sprintf(`{"run_id":"R1","sequence":4,"kind":"approval_decided","approval_decision":{"request_id":"decision","approval_id":"A1","requested_sequence":2,"sha256":%q,"decision":"deny"}}`, hash), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) { sendJSON(t, w, tc.body) })
			c := client.New(h.socket)
			var err error
			if tc.decide {
				_, err = c.DecideApproval(bounded(t), "R1", protocol.ApprovalDecision{RequestID: "decision",
					ApprovalID: "A1", RequestedSequence: 3, SHA256: hash, Decision: "deny"})
			} else {
				_, err = c.PendingApprovals(bounded(t), "R1")
			}
			if !errors.Is(err, protocol.ErrProtocol) {
				t.Fatalf("mismatched approval accepted: %v", err)
			}
		})
	}
}

func TestApprovalPolicyIsExplicitInSubmission(t *testing.T) {
	submissions := make(chan protocol.Request, 1)
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		var input protocol.Request
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
		}
		submissions <- input
		sendJSON(t, w, `{"id":"R1","state":"running","sequence":1}`)
	})
	_, err := h.run(bounded(t), "run", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
		"--prompt", "write a file", "--workspace", "/work", "--allow-write", "--allow-exec=false", "--approval-policy", "ask", "--detach")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case input := <-submissions:
		if input.ApprovalPolicy != "ask" || !input.AllowWrite || input.AllowExec {
			t.Fatalf("policy changed or widened grants: %+v", input)
		}
	default:
		t.Fatal("submission did not reach core")
	}
}
