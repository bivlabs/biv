package cli_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestDraftIntentPresenceDistinguishesOldCoreFromExplicitlyUnpinned(t *testing.T) {
	hash := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name, field string
		known, pin  bool
	}{
		{"old core", "", false, false},
		{"explicit none", `,"intent":null`, true, false},
		{"selected", `,"intent":{"id":"intent","revision":2,"sha256":"` + hash + `"}`, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"workspace":"/work","text":"draft","revision":3,"updated_at":"2026-11-08T00:00:00Z"` + tc.field + `,"native":9007199254740993}`
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) { sendJSON(t, w, body) })
			got, err := client.New(h.socket).Draft(bounded(t), protocol.DraftKey{Workspace: "/work"})
			if err != nil || got.IntentKnown != tc.known || (got.Intent != nil) != tc.pin {
				t.Fatalf("intent presence lost: %+v %v", got, err)
			}
			if tc.pin && *got.Intent != (protocol.IntentReference{ID: "intent", Revision: 2, SHA256: hash}) {
				t.Fatal("saved pin was changed")
			}
			raw, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			equalJSON(t, raw, body)
		})
	}
}

func TestDraftCommandsSelectAndExplicitlyClearIntent(t *testing.T) {
	workspace, hash := t.TempDir(), strings.Repeat("b", 64)
	for _, clear := range []bool{false, true} {
		t.Run(fmt.Sprintf("clear=%t", clear), func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				var change protocol.DraftChange
				if r.Method != http.MethodPut || json.NewDecoder(r.Body).Decode(&change) != nil {
					t.Error("invalid draft write")
				}
				if change.Text != "draft" || change.ClearIntent != clear ||
					(change.Intent == nil) != clear {
					t.Errorf("draft selection changed: %+v", change)
				}
				if !clear && (change.Intent == nil ||
					*change.Intent != (protocol.IntentReference{ID: "intent", Revision: 2, SHA256: hash})) {
					t.Error("wrong selected intent")
				}
				sendJSON(t, w, fmt.Sprintf(`{"workspace":%q,"request_id":"save","revision":4,"updated_at":"2026-11-08T00:00:00Z"}`, workspace))
			})
			args := []string{"draft", "save", "--workspace", workspace, "--request-id", "save",
				"--revision", "3", "--text", "draft"}
			if clear {
				args = append(args, "--clear-intent")
			} else {
				args = append(args, "--intent", "intent", "--intent-revision", "2", "--intent-sha256", hash)
			}
			if _, err := h.run(bounded(t), args...); err != nil {
				t.Fatal(err)
			}
		})
	}
}
