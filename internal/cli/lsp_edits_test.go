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

func advancedReply(t *testing.T) (protocol.LSPEditRequest, string, string) {
	t.Helper()
	input := protocol.LSPEditRequest{RequestID: "preview", ServerID: "server",
		Query: protocol.LSPQueryRequest{Method: "rename", Path: "main.go", NewName: "renamed"}}
	hash := func(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }
	before, after := hash("old\n"), hash("renamed\n")
	diff := fmt.Sprintf(`{"changes":[{"path":"main.go","kind":"modified","before":{"path":"main.go","kind":"file","mode":0,"size":4,"sha256":%q},"after":{"path":"main.go","kind":"file","mode":0,"size":8,"sha256":%q},"type_changed":false,"mode_changed":false,"content_changed":true,"binary":false,"diff":"--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-old\n+renamed\n","incomplete":false,"truncated":false}],"incomplete":false,"truncated":false}`, before, after)
	query, err := json.Marshal(input.Query)
	if err != nil {
		t.Fatal(err)
	}
	file := fmt.Sprintf(`{"path":"main.go","uri":"file:///workspace/main.go","version":1,"before_sha256":%q,"after_sha256":%q,"text":"renamed\n"}`, before, after)
	unsigned := fmt.Sprintf(`{"index":0,"title":"Rename to renamed","kind":"rename","available":false,"files":[%s],"diff":%s}`, file, diff)
	candidateHash := hash(fmt.Sprintf(`{"server_id":"server","query":%s,"candidate":%s}`, query, unsigned))
	candidate := strings.Replace(unsigned, `"available":false`, `"available":true,"sha256":"`+candidateHash+`"`, 1)
	reply := fmt.Sprintf(`{"result":{"server_id":"server","method":"rename","path":"main.go","uri":"file:///workspace/main.go","document_version":1,"document_sha256":%q,"after_sha256":%q,"current":true,"position_encoding":"utf-16","source":"response","version_status":"matched","message":{"jsonrpc":"2.0","id":1,"result":{"native":9007199254740993123}},"payload":{"native":9007199254740993123},"query":%s,"documents":[{"path":"main.go","uri":"file:///workspace/main.go","version":1,"sha256":%q,"after_sha256":%q,"text":"old\n","current":true}],"candidates":[%s]},"future":9007199254740993123}`, before, before, query, before, before, candidate)
	return input, reply, candidateHash
}

func TestAdvancedLSPReviewVerifiesFullPreviewAndKeepsNativeJSON(t *testing.T) {
	input, reply, _ := advancedReply(t)
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	event := fmt.Sprintf(`{"sequence":10,"run_id":"run","kind":"lsp_edit_reviewed","lsp_edit_review":{"request":%s,"reply":%s},"native":9007199254740993123}`, body, reply)
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/runs/run/lsp-reviews":
			var got protocol.LSPEditRequest
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Error(err)
			}
			if got.Query.NewName != "renamed" || got.ServerID != "server" || got.RequestID != "preview" {
				t.Error("LSP review request changed")
			}
			sendJSON(t, w, event)
		case "/v1/lsp/server/query":
			sendJSON(t, w, reply)
		default:
			t.Errorf("unexpected request: %s", r.URL)
			w.WriteHeader(404)
		}
	})
	input.Query.Documents = []string{}
	record, err := client.New(h.socket).ReviewLSPEdit(bounded(t), "run", input)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, raw, event)
	queried, err := client.New(h.socket).QueryLSP(bounded(t), "server", input.Query)
	if err != nil || len(queried.Result.Candidates) != 1 || !queried.Result.Candidates[0].Available {
		t.Fatalf("advanced query validation: %+v, %v", queried, err)
	}
	out, err := h.run(bounded(t), "lsp", "review", "--run", "run", "--request-id", "preview",
		"--method", "rename", "--path", "main.go", "--new-name", "renamed", "server")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, out, event)
}

func TestAdvancedLSPResultRejectsChangedFilesQueryAndDiff(t *testing.T) {
	input, reply, _ := advancedReply(t)
	for _, tc := range []struct{ name, old, replacement string }{
		{"after content", `"text":"renamed\n"`, `"text":"wrong\n"`},
		{"query target", `"new_name":"renamed"`, `"new_name":"other"`},
		{"diff", `+renamed\n`, `+hidden-change\n`},
		{"version", `"version":1,"before_sha256"`, `"version":2,"before_sha256"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			broken := strings.Replace(reply, tc.old, tc.replacement, 1)
			if broken == reply {
				t.Fatal("negative control did not change the fixture")
			}
			h := newHarness(t, func(w http.ResponseWriter, _ *http.Request) { sendJSON(t, w, broken) })
			if _, err := client.New(h.socket).QueryLSP(bounded(t), "server", input.Query); !errors.Is(err, protocol.ErrProtocol) {
				t.Fatalf("changed preview was accepted: %v", err)
			}
		})
	}
}

func TestLSPDecisionKeepsExactReceiptAndReportsUnverifiedAttempts(t *testing.T) {
	_, _, hash := advancedReply(t)
	input := protocol.LSPEditDecision{RequestID: "decision", ReviewSequence: 10, CandidateIndex: 0, SHA256: hash, Decision: "approve"}
	for _, state := range []string{"applied", "attempted", "partial", "applied-sync-error"} {
		t.Run(state, func(t *testing.T) {
			body, _ := json.Marshal(input)
			kind, fields := "lsp_edit_finished", `"files":[{"path":"main.go","state":"applied","sha256":"`+strings.Repeat("a", 64)+`"}]`
			if state == "attempted" {
				kind, fields = "lsp_edit_started", `"files":[]`
			} else if state == "partial" {
				fields += `,"error":"later file changed"`
			} else if state == "applied-sync-error" {
				fields += `,"synchronization_error":"fixture server stopped"`
			}
			event := fmt.Sprintf(`{"run_id":"run","sequence":12,"kind":%q,"lsp_edit_receipt":{"input":%s,"state":%q,%s},"future":9007199254740993123}`, kind, body, strings.TrimSuffix(state, "-sync-error"), fields)
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/runs/run/lsp-decisions" {
					t.Error("decision target changed")
				}
				var got protocol.LSPEditDecision
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got != input {
					t.Errorf("decision changed: %+v %v", got, err)
				}
				sendJSON(t, w, event)
			})
			out, err := h.run(bounded(t), "lsp", "decide", "--run", "run", "--request-id", "decision",
				"--review-sequence", "10", "--candidate", "0", "--sha256", hash, "--decision", "approve")
			if (err == nil) != (state == "applied") {
				t.Fatalf("%s exit result: %v", state, err)
			}
			equalJSON(t, out, event)
		})
	}
}
