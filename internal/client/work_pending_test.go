package client

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestPendingWorkNeverReturnsAnUnboundOrPartialPage(t *testing.T) {
	hash := strings.Repeat("a", 64)
	item := `{"ref":{"run_id":"original","receipt_sequence":12,"receipt_sha256":"` + hash + `","item_index":0},"workspace":"/a b","session_id":"session","kind":"partial","final":{"run_id":"original","sequence":8,"sha256":"` + hash + `"},"item":{"text":{"text":"Later","start":3,"end":8},"reason":{"text":"Why","start":11,"end":14}},"resume_state":"idle","latest_attempt":{"run_id":"try","state":"failed"}}`
	page := `{"version":1,"observed_at":"2026-11-24T13:00:00Z","items":[` + item + `],"next_cursor":"next"}`
	for _, tc := range []struct{ name, from, to string }{
		{"exact", "", ""}, {"unavailable", "", ""}, {"unclean", "", ""}, {"bad-limit", "", ""},
		{"cross-workspace", "/a b", "/a"}, {"cross-final", `"run_id":"original","sequence":8`, `"run_id":"other","sequence":8`},
		{"late-final", `"sequence":8`, `"sequence":12`}, {"missing-index", `,"item_index":0`, ``},
		{"wrong-hash", hash, strings.ToUpper(hash)}, {"excess-items", item, item + `,` + item}, {"stalled", `"next"`, `"last&x"`},
		{"unordered", item, item + `,` + strings.Replace(item, `"run_id":"original"`, `"run_id":"a"`, 2)},
		{"unknown-member", `"kind":"partial"`, `"intent_accepted":true,"kind":"partial"`}, {"null-items", `[` + item + `]`, `null`},
		{"attempt-replaces-origin", `"run_id":"try"`, `"run_id":"original"`}, {"wrong-status", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limit := 1
			if tc.name == "unordered" {
				limit = 2
			}
			var reads atomic.Int32
			c := modelDefaultClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				q := r.URL.Query()
				if r.Method != "GET" || r.URL.Path != "/v1/work/pending" || q.Get("workspace") != "/a b" || q.Get("limit") != fmt.Sprint(limit) || q.Get("cursor") != "last&x" {
					t.Errorf("wrong lookup: %s %s", r.Method, r.URL)
				}
				if tc.name == "unavailable" {
					w.WriteHeader(503)
					fmt.Fprint(w, `{"error":"incomplete source","code":"work_pending_unavailable"}`)
					return
				}
				if tc.name == "wrong-status" {
					w.WriteHeader(202)
				}
				data := page
				if tc.from != "" {
					data = strings.Replace(data, tc.from, tc.to, 1)
				}
				fmt.Fprint(w, data)
			}))
			ws := "/a b"
			if tc.name == "unclean" {
				ws += "/.."
			}
			if tc.name == "bad-limit" {
				limit = 201
			}
			got, err := c.PendingWork(t.Context(), ws, limit, "last&x")
			switch tc.name {
			case "exact":
				if err != nil || len(got.Items) != 1 || got.NextCursor != "next" || got.Items[0].Ref.RunID != "original" || got.Items[0].LatestAttempt.RunID != "try" || got.Items[0].Final.Sequence != 8 {
					t.Fatalf("lost source identity or next observation: %+v %v", got, err)
				}
			case "unclean", "bad-limit":
				if !errors.Is(err, protocol.ErrInvalid) || reads.Load() != 0 {
					t.Fatalf("lookup not gated: %d %v", reads.Load(), err)
				}
			case "unavailable":
				var h *HTTPError
				if !errors.As(err, &h) || h.Status != 503 || h.Code != "work_pending_unavailable" || got.Items != nil {
					t.Fatalf("converted unavailable source to a page: %+v %v", got, err)
				}
			default:
				if !errors.Is(err, protocol.ErrProtocol) || got.Items != nil || got.NextCursor != "" {
					t.Fatalf("accepted malformed or partial page: %+v %v", got, err)
				}
			}
		})
	}
}
