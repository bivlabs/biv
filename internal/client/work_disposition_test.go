package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestSubmitWorkAsksForOneDisposition(t *testing.T) {
	for _, mode := range []string{"work", "plan"} {
		t.Run(mode, func(t *testing.T) {
			c, posted, paths := workClient(t)
			input := protocol.Request{RequestID: "req", Provider: "openai", Auth: "oauth", Model: "fixture", Mode: mode, Workspace: "/project", Prompt: "inspect", Instructions: "Preserve explicit policy."}
			r, err := c.SubmitWork(t.Context(), input)
			if err != nil || r.ID != "work-run" || !reflect.DeepEqual(*paths, []string{"POST /v1/runs"}) {
				t.Fatalf("submitted paths: %v, %v", *paths, err)
			}
			got := (*posted)[0]
			if got.WorkDisposition != (protocol.WorkDispositionRequest{Version: 1}) || !strings.HasPrefix(got.Instructions, input.Instructions) || got.Instructions == input.Instructions {
				t.Fatalf("missing negotiation or replaced explicit policy: %+v", got)
			}
			got.Instructions, got.WorkDisposition = input.Instructions, protocol.WorkDispositionRequest{}
			if !reflect.DeepEqual(got, input) {
				t.Fatal("negotiation changed the ordinary request")
			}
		})
	}
}

func TestWorkResumeBindsTheAdmittedRequestAndPreservesRefusals(t *testing.T) {
	ref := protocol.PendingRef{RunID: "origin", ReceiptSequence: 17, ReceiptSHA256: strings.Repeat("a", 64), ItemIndex: 0}
	input := protocol.Request{RequestID: "new", SessionID: "session", Mode: "work", Workspace: "/w", Provider: "openai", Auth: "oauth", Model: "fixture", Prompt: "resume", WorkDisposition: protocol.WorkDispositionRequest{Version: 1, Resume: &ref}}
	for _, scenario := range []string{"exact", "cleaned-workspace", "refused", "binding_mismatch", "dropped", "changed-index", "changed-hash", "changed-origin", "changed-sequence", "changed-workspace", "changed-id", "child", "null", "wrong-status"} {
		t.Run(scenario, func(t *testing.T) {
			input := input
			if scenario == "cleaned-workspace" {
				input.Workspace = "/w/./"
			}
			var posts atomic.Int32
			c := modelDefaultClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/runs" || r.Method != "POST" {
					t.Errorf("unexpected route: %s", r.URL)
					http.NotFound(w, r)
					return
				}
				if posts.Add(1) != 1 {
					t.Error("retried refused resume")
					http.Error(w, "duplicate", 400)
					return
				}
				var q protocol.Request
				if err := json.NewDecoder(r.Body).Decode(&q); err != nil || !reflect.DeepEqual(q.WorkDisposition, input.WorkDisposition) {
					t.Errorf("changed resume on wire: %+v %v", q.WorkDisposition, err)
					http.Error(w, "bad", 400)
					return
				}
				status := 202
				header := `"id":"run","session_id":"session","state":"running","sequence":1`
				switch scenario {
				case "refused", "binding_mismatch":
					w.WriteHeader(409)
					code := "work_pending_busy"
					if scenario == "binding_mismatch" {
						code = scenario
					}
					fmt.Fprintf(w, `{"error":"conflict","code":%q}`, code)
					return
				case "dropped":
					q.WorkDisposition = protocol.WorkDispositionRequest{}
				case "changed-index":
					q.WorkDisposition.Resume.ItemIndex++
				case "changed-origin":
					q.WorkDisposition.Resume.RunID = "alien"
				case "changed-hash":
					q.WorkDisposition.Resume.ReceiptSHA256 = strings.Repeat("b", 64)
				case "changed-sequence":
					q.WorkDisposition.Resume.ReceiptSequence++
				case "changed-workspace":
					q.Workspace = "/other"
				case "cleaned-workspace":
					q.Workspace = "/w"
				case "changed-id":
					q.RequestID = "other"
				case "child":
					header += `,"parent_run_id":"parent"`
				case "wrong-status":
					status = 200
				}
				raw, err := json.Marshal(q)
				if err != nil {
					t.Error(err)
					return
				}
				if scenario == "null" {
					raw = []byte(`{"mode":"work","work_disposition":null}`)
				}
				w.WriteHeader(status)
				fmt.Fprintf(w, `{%s,"request":%s}`, header, raw)
			}))
			run, err := c.SubmitWork(t.Context(), input)
			switch scenario {
			case "exact", "cleaned-workspace":
				if err != nil || run.ID != "run" {
					t.Fatalf("lost exact admission: %v", err)
				}
			case "refused", "binding_mismatch":
				var h *HTTPError
				code := "work_pending_busy"
				if scenario == "binding_mismatch" {
					code = scenario
				}
				if !errors.As(err, &h) || h.Status != 409 || h.Code != code || posts.Load() != 1 {
					t.Fatalf("lost refusal or retried: %d, %v", posts.Load(), err)
				}
			default:
				if !errors.Is(err, protocol.ErrProtocol) || run.ID != "" {
					t.Fatalf("accepted different admission: %s, %v", run.ID, err)
				}
			}
		})
	}
}
