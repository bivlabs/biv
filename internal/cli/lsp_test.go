package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestLSPQueryRetainsNativeLocationsAndOriginalReply(t *testing.T) {
	hash := strings.Repeat("a", 64)
	body := fmt.Sprintf(`{"result":{"server_id":"L1","method":"definition","path":"main.go","uri":"file:///work/main.go","document_version":2,"document_sha256":%q,"after_sha256":%q,"current":true,"position_encoding":"utf-16","source":"response","version_status":"matched","message":{"jsonrpc":"2.0","id":9007199254740993,"result":[{"targetUri":"file:///outside/dep.go","targetRange":{"start":{"line":1,"character":2},"end":{"line":1,"character":9}},"vendor":9007199254740995}]},"payload":[{"targetUri":"file:///outside/dep.go","vendor":9007199254740995}],"future":9007199254740997},"native":{"value":9007199254740999}}`, hash, hash)
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		var query protocol.LSPQueryRequest
		if r.Method != "POST" || r.URL.Path != "/v1/lsp/L1/query" ||
			json.NewDecoder(r.Body).Decode(&query) != nil || query.Path != "main.go" ||
			query.Method != "definition" || query.Line != 1 || query.Character != 6 {
			t.Errorf("query changed: %s %s %+v", r.Method, r.URL, query)
		}
		sendJSON(t, w, body)
	})
	output, err := h.run(bounded(t), "lsp", "query", "--method", "definition", "--path", "main.go",
		"--line", "1", "--character", "6", "L1")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output, body)
}

func TestLSPQueryRefusesFalseFreshnessAndKeepsFailureEvidence(t *testing.T) {
	hash := strings.Repeat("b", 64)
	for _, tc := range []struct {
		name, server, status, after, operationError string
		current, valid                              bool
	}{
		{"other server", "L2", "matched", hash, "", true, false},
		{"unversioned", "L1", "unversioned", hash, "", true, false},
		{"changed document", "L1", "matched", strings.Repeat("c", 64), "", true, false},
		{"error marked current", "L1", "matched", hash, "query failed", true, false},
		{"stale error evidence", "L1", "stale", hash, "deadline exceeded", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"result":{"server_id":%q,"method":"diagnostics","path":"main.go","uri":"file:///work/main.go","document_version":2,"document_sha256":%q,"after_sha256":%q,"current":%t,"position_encoding":"utf-16","source":"push","version_status":%q,"message":{"jsonrpc":"2.0","method":"textDocument/publishDiagnostics","params":{"uri":"file:///work/main.go","version":1,"diagnostics":[]}},"payload":{"uri":"file:///work/main.go","version":1,"diagnostics":[]}},"error":%q}`, tc.server, hash, tc.after, tc.current, tc.status, tc.operationError)
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) { sendJSON(t, w, body) })
			reply, err := client.New(h.socket).QueryLSP(bounded(t), "L1", protocol.LSPQueryRequest{Method: "diagnostics", Path: "main.go"})
			if !tc.valid {
				if !errors.Is(err, protocol.ErrProtocol) {
					t.Fatalf("invalid freshness accepted: %v", err)
				}
			} else {
				if err != nil || reply.Result.Current || reply.Error != tc.operationError {
					t.Fatalf("error evidence dropped: %+v %v", reply, err)
				}
				encoded, err := json.Marshal(reply)
				if err != nil {
					t.Fatal(err)
				}
				equalJSON(t, encoded, body)
			}
		})
	}
}
