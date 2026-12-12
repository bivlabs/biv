package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestDraftCommandsPreserveScopeTextAndOriginalReceipts(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "draft & space")
	record := fmt.Sprintf(`{"workspace":%q,"session_id":"S1","text":"한글\n  exact","revision":3,"updated_at":"2026-11-07T00:00:00Z","future":{"native":9007199254740993}}`, workspace)
	receipt := fmt.Sprintf(`{"workspace":%q,"session_id":"S1","request_id":"save","revision":4,"updated_at":"2026-11-07T00:00:01Z","future":9007199254740993}`, workspace)
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if r.URL.Path != "/v1/drafts" || r.URL.Query().Get("workspace") != workspace || r.URL.Query().Get("session_id") != "S1" {
				t.Errorf("draft query changed: %s", r.URL)
			}
			sendJSON(t, w, record)
		case http.MethodPut:
			var change protocol.DraftChange
			if err := json.NewDecoder(r.Body).Decode(&change); err != nil || change.Workspace != workspace ||
				change.SessionID != "S1" || change.ExpectedRevision != 3 || change.Text != "한글\n  edited" || change.RequestID != "save" {
				t.Errorf("draft change differed: %+v %v", change, err)
			}
			sendJSON(t, w, receipt)
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	})
	output, err := h.run(bounded(t), "draft", "get", "--workspace", workspace, "--session", "S1")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output, record)
	output, err = h.run(bounded(t), "draft", "save", "--workspace", workspace, "--session", "S1",
		"--request-id", "save", "--revision", "3", "--text", "한글\n  edited")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output, receipt)
}

func TestDraftClientRejectsCrossScopeOrMismatchedRevision(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		save       bool
	}{
		{"other workspace", `{"workspace":"/other","session_id":"S","text":"","revision":0}`, false},
		{"other session", `{"workspace":"/work","session_id":"X","text":"","revision":0}`, false},
		{"invented initial text", `{"workspace":"/work","session_id":"S","text":"unexpected","revision":0}`, false},
		{"wrong revision", `{"workspace":"/work","session_id":"S","request_id":"save","revision":4,"updated_at":"2026-11-07T00:00:00Z"}`, true},
		{"wrong request", `{"workspace":"/work","session_id":"S","request_id":"other","revision":2,"updated_at":"2026-11-07T00:00:00Z"}`, true},
		{"wrong receipt scope", `{"workspace":"/other","session_id":"S","request_id":"save","revision":2,"updated_at":"2026-11-07T00:00:00Z"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) { sendJSON(t, w, tc.body) })
			c, key := client.New(h.socket), protocol.DraftKey{Workspace: "/work", SessionID: "S"}
			var err error
			if tc.save {
				_, err = c.SaveDraft(bounded(t), protocol.DraftChange{DraftKey: key, RequestID: "save", ExpectedRevision: 1, Text: "text"})
			} else {
				_, err = c.Draft(bounded(t), key)
			}
			if !errors.Is(err, protocol.ErrProtocol) {
				t.Fatalf("invalid draft response accepted: %v", err)
			}
		})
	}
}

func TestInvalidDraftInputNeverContactsCore(t *testing.T) {
	var calls atomic.Int32
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(500) })
	for _, args := range [][]string{
		{"draft"}, {"draft", "save"}, {"draft", "save", "--text", "x", "--stdin"},
		{"draft", "get", "--session", "../S"}, {"draft", "clear", "--request-id", "../id"},
		{"draft", "save", "--text", strings.Repeat("x", (1<<20)+1)},
	} {
		if _, err := h.run(bounded(t), args...); err == nil {
			t.Fatalf("invalid arguments accepted: %v", args[:min(2, len(args))])
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid draft requests reached core: %d", calls.Load())
	}
}

func TestDraftClearExplicitImagesRemainStableAfterRemoval(t *testing.T) {
	_, ref := imageFixture(t)
	var first []byte
	puts := 0
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			images := []protocol.ImageRef{ref}
			if puts > 0 {
				images = []protocol.ImageRef{}
			}
			body, err := json.Marshal(images)
			if err != nil {
				t.Error(err)
				return
			}
			sendJSON(t, w, `{"workspace":"/work","text":"","images":`+string(body)+`,"revision":2,"updated_at":"2026-11-07T00:00:00Z"}`)
			return
		}
		var change protocol.DraftChange
		if err := json.NewDecoder(r.Body).Decode(&change); err != nil || change.Images == nil || len(*change.Images) != 0 {
			t.Errorf("clear did not explicitly remove images: %+v %v", change, err)
			w.WriteHeader(400)
			return
		}
		body, err := json.Marshal(change)
		if err != nil {
			t.Error(err)
			return
		}
		if puts == 0 {
			first = body
		} else {
			equalJSON(t, body, string(first))
		}
		puts++
		sendJSON(t, w, `{"workspace":"/work","request_id":"clear","revision":3,"updated_at":"2026-11-07T00:00:01Z"}`)
	})
	for range 2 {
		if _, err := h.run(bounded(t), "draft", "clear", "--workspace", "/work", "--revision", "2", "--request-id", "clear"); err != nil {
			t.Fatal(err)
		}
	}
}
