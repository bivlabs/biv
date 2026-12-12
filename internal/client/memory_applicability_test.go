package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestApplicabilityLookupRejectsUnboundPreviewsWithoutExposingTokens(t *testing.T) {
	id, digest := strings.Repeat("a", 64), strings.Repeat("b", 64)
	item := `{"id":"` + id + `","revision":0,"state":"pending","scope":"user","digest":"` + digest +
		`","allowed_actions":["confirm","dismiss"],"basis":"two_projects","type":"preference","text":"Use clear explanations.","project_count":2,"token":"PRIVATE-PREVIEW","token_expires_at":"2026-11-25T12:05:00Z"}`
	page := `{"version":1,"items":[` + item + `]}`
	for _, tc := range []struct{ name, from, to string }{
		{"exact", "", ""}, {"read-only", "", ""}, {"opaque-withdrawal", "", ""}, {"local-declaration", "", ""},
		{"no-session", "", ""}, {"wrong-status", "", ""}, {"opaque-pending", "", ""},
		{"null-items", `[` + item + `]`, `null`},
		{"missing-revision", `"revision":0,`, ""},
		{"duplicate-revision", `"revision":0`, `"revision":0,"revision":1`},
		{"wrong-scope", `"scope":"user"`, `"scope":"workspace"`},
		{"hidden-basis", `"basis":"two_projects",`, ""},
		{"wrong-count", `"project_count":2`, `"project_count":1`},
		{"no-token", `"token":"PRIVATE-PREVIEW",`, ""},
		{"unknown-action", `"confirm"`, `"publish"`},
		{"repeated-action", `"confirm","dismiss"`, `"confirm","confirm"`},
		{"unrequested-declaration", `"confirm"`, `"declare"`},
		{"reactivating-list", `"revision":0,"state":"pending"`, `"revision":4,"state":"withdrawn"`},
		{"other-selection", id, strings.Repeat("c", 64)},
		{"unknown-field", `"version":1`, `"version":1,"secret":"PRIVATE-PREVIEW"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			c := modelDefaultClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if r.Method != http.MethodGet || r.URL.Path != "/v1/memory/applicability" ||
					r.URL.Query().Get("workspace") != "/a b" || r.URL.Query().Get("session_id") != "session" {
					t.Errorf("unexpected lookup: %s %s", r.Method, r.URL)
				}
				if tc.name == "wrong-status" {
					w.WriteHeader(http.StatusAccepted)
				}
				body := page
				if tc.from != "" {
					body = strings.Replace(body, tc.from, tc.to, 1)
				}
				switch tc.name {
				case "read-only":
					body = strings.Replace(body, `"allowed_actions":["confirm","dismiss"]`, `"allowed_actions":[]`, 1)
					body = strings.Replace(body, `,"token":"PRIVATE-PREVIEW","token_expires_at":"2026-11-25T12:05:00Z"`, "", 1)
				case "opaque-withdrawal", "opaque-pending":
					body = `{"version":1,"items":[{"id":"` + id + `","revision":5,"state":"held","scope":"user","digest":"` + digest +
						`","allowed_actions":["withdraw"],"token":"PRIVATE-PREVIEW","token_expires_at":"2026-11-25T12:05:00Z"}]}`
					if tc.name == "opaque-pending" {
						body = strings.Replace(body, `"revision":5,"state":"held"`, `"revision":0,"state":"pending"`, 1)
						body = strings.Replace(body, `"allowed_actions":["withdraw"],"token":"PRIVATE-PREVIEW","token_expires_at":"2026-11-25T12:05:00Z"`, `"allowed_actions":[]`, 1)
					}
				case "local-declaration":
					if r.URL.Query().Get("local_uid") != "local-note" || r.URL.Query().Get("local_revision") != "3" {
						t.Error("declaration preview lost the selected local revision")
					}
					body = strings.ReplaceAll(body, `"two_projects"`, `"owner_declaration"`)
					body = strings.Replace(body, `"project_count":2`, `"project_count":1`, 1)
					body = strings.Replace(body, `"confirm","dismiss"`, `"declare"`, 1)
				}
				fmt.Fprint(w, body)
			}))
			query := protocol.MemoryApplicabilityQuery{Workspace: "/a b", SessionID: "session"}
			if tc.name == "no-session" {
				query.SessionID = ""
			}
			if tc.name == "other-selection" {
				query.ID = id
			}
			if tc.name == "local-declaration" {
				query.LocalUID, query.LocalRevision = "local-note", 3
			}
			got, err := c.MemoryApplicability(t.Context(), query)
			switch tc.name {
			case "exact", "local-declaration":
				if err != nil || len(got.Items) != 1 || got.Items[0].ID != id ||
					got.Items[0].Text != "Use clear explanations." || got.Items[0].Token != "PRIVATE-PREVIEW" {
					t.Fatalf("exact preview was not available: %v", err)
				}
			case "read-only":
				if err != nil || len(got.Items) != 1 || got.Items[0].Text != "Use clear explanations." || len(got.Items[0].AllowedActions) != 0 || got.Items[0].Token != "" {
					t.Fatalf("read-only preview was lost or gained authority: %v", err)
				}
			case "opaque-withdrawal":
				if err != nil || len(got.Items) != 1 || got.Items[0].Text != "" || got.Items[0].Basis != "" || got.Items[0].ProjectCount != 0 ||
					len(got.Items[0].AllowedActions) != 1 || got.Items[0].AllowedActions[0] != "withdraw" {
					t.Fatalf("opaque withdrawal was lost or exposed its basis: %v", err)
				}
			case "no-session":
				if !errors.Is(err, protocol.ErrInvalid) || reads.Load() != 0 {
					t.Fatalf("unavailable management sent a lookup: %d %v", reads.Load(), err)
				}
			default:
				if !errors.Is(err, protocol.ErrProtocol) || got.Items != nil {
					t.Fatalf("accepted an invalid preview: %v", err)
				}
			}
			if err != nil && strings.Contains(err.Error(), "PRIVATE-PREVIEW") {
				t.Fatal("preview token escaped into an error")
			}
		})
	}
}

func TestApplicabilityChangeKeepsExactRetryAndRejectsDifferentReceipts(t *testing.T) {
	change := protocol.MemoryApplicabilityChange{Version: 1, Workspace: "/work", SessionID: "session",
		ID: strings.Repeat("a", 64), Digest: strings.Repeat("b", 64), Token: "PRIVATE-PREVIEW",
		Action: "confirm", RequestID: "confirm-once", OwnerInput: new(protocol.OwnerInput)}
	for _, scenario := range []string{"exact-retry", "stale", "wrong-id", "wrong-request", "wrong-digest", "wrong-action", "wrong-revision", "wrong-state", "token-in-receipt", "missing-revision", "wrong-status", "no-user-choice", "pasted-payload"} {
		t.Run(scenario, func(t *testing.T) {
			var posts atomic.Int32
			var first []byte
			c := modelDefaultClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/memory/applicability" {
					t.Errorf("unexpected mutation route: %s %s", r.Method, r.URL)
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				if posts.Add(1) == 1 {
					first = body
				} else if !bytes.Equal(first, body) {
					t.Error("retry changed the original request")
				}
				var sent protocol.MemoryApplicabilityChange
				if err := json.Unmarshal(body, &sent); err != nil || sent.Token != change.Token ||
					sent.RequestID != change.RequestID || sent.OwnerInput == nil {
					t.Error("request lost its original confirmation")
				}
				if scenario == "stale" {
					w.WriteHeader(http.StatusConflict)
					fmt.Fprint(w, `{"error":"preview changed","code":"memory_applicability_stale"}`)
					return
				}
				receipt := `{"version":1,"id":"` + change.ID + `","scope":"user","action":"confirm","state":"active","request_id":"confirm-once","expected_revision":0,"revision":7,"digest":"` + change.Digest + `","time":"2026-11-25T12:00:00Z"}`
				replacements := map[string][2]string{
					"wrong-id": {change.ID, strings.Repeat("c", 64)}, "wrong-request": {"confirm-once", "other"},
					"wrong-digest": {change.Digest, strings.Repeat("c", 64)}, "wrong-action": {`"action":"confirm"`, `"action":"withdraw"`},
					"wrong-revision":   {`"expected_revision":0`, `"expected_revision":1`},
					"wrong-state":      {`"state":"active"`, `"state":"withdrawn"`},
					"token-in-receipt": {`"version":1`, `"version":1,"token":"PRIVATE-PREVIEW"`},
					"missing-revision": {`"expected_revision":0,`, ""},
				}
				if pair, ok := replacements[scenario]; ok {
					receipt = strings.Replace(receipt, pair[0], pair[1], 1)
				}
				if scenario == "wrong-status" {
					w.WriteHeader(http.StatusCreated)
				}
				fmt.Fprint(w, receipt)
			}))
			input := change
			if scenario == "no-user-choice" {
				input.OwnerInput = nil
			}
			if scenario == "pasted-payload" {
				input.OwnerInput = &protocol.OwnerInput{Pasted: []protocol.TextSpan{{Start: 0, End: 1}}}
			}
			got, err := c.ChangeMemoryApplicability(t.Context(), input)
			switch scenario {
			case "exact-retry":
				if err != nil || got.State != "active" || got.Revision != 7 {
					t.Fatalf("exact receipt rejected: %v", err)
				}
				replayed, err := c.ChangeMemoryApplicability(t.Context(), input)
				if err != nil || replayed != got || posts.Load() != 2 {
					t.Fatalf("explicit retry did not retain the receipt: %v", err)
				}
			case "stale":
				var refusal *HTTPError
				if !errors.As(err, &refusal) || refusal.Code != "memory_applicability_stale" || posts.Load() != 1 {
					t.Fatalf("refusal changed or was retried automatically: %v", err)
				}
			case "no-user-choice", "pasted-payload":
				if !errors.Is(err, protocol.ErrInvalid) || posts.Load() != 0 {
					t.Fatalf("missing explicit choice sent a mutation: %v", err)
				}
			default:
				if !errors.Is(err, protocol.ErrProtocol) || got.ID != "" {
					t.Fatalf("different receipt accepted: %v", err)
				}
			}
			if err != nil && strings.Contains(err.Error(), change.Token) {
				t.Fatal("token escaped into an error")
			}
		})
	}
}
