package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func queueRequest(t *testing.T) protocol.Request {
	t.Helper()
	return protocol.Request{RequestID: "job", SessionID: "session", Provider: "openai", Auth: "oauth",
		Model: "chosen", Prompt: "follow-up", Workspace: t.TempDir(), Mode: "plan",
		MaxTurns: 2, MaxTokens: 100, Timeout: 30, Reasoning: protocol.Reasoning{Effort: "high"}}
}

func TestQueueClientVerifiesMutationAndRetainsOriginalReceipt(t *testing.T) {
	for _, drop := range []bool{false, true} {
		t.Run(fmt.Sprint(drop), func(t *testing.T) {
			request := queueRequest(t)
			request.Images = []protocol.ImageRef{}
			key := protocol.QueueKey{Workspace: request.Workspace, SessionID: request.SessionID}
			input := protocol.QueueChange{QueueKey: key, RequestID: "add-once", Action: "add", AfterRunID: "source", Request: &request}
			var original string
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/queues" {
					t.Error("queue mutation used another endpoint")
				}
				var got protocol.QueueChange
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					t.Error(err)
					return
				}
				if drop {
					got.Request.Reasoning = protocol.Reasoning{}
				}
				change, err := json.Marshal(got)
				if err != nil {
					t.Error(err)
					return
				}
				scope, err := json.Marshal(key)
				if err != nil {
					t.Error(err)
					return
				}
				original = fmt.Sprintf(`{"version":1,"revision":1,"time":"2026-11-07T12:00:00Z","key":%s,"kind":"change","change":%s,"future":{"integer":9007199254740993}}`, scope, change)
				sendJSON(t, w, original)
			})
			event, err := client.New(h.socket).ChangeQueue(bounded(t), input)
			if drop {
				if !errors.Is(err, protocol.ErrProtocol) {
					t.Fatalf("changed queued settings accepted: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			equalJSON(t, data, original)
		})
	}
}

func TestQueueCLIReadsScopeAndChecksEventCursor(t *testing.T) {
	request := queueRequest(t)
	key := protocol.QueueKey{Workspace: request.Workspace, SessionID: request.SessionID}
	reqJSON, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	keyJSON, err := json.Marshal(key)
	if err != nil {
		t.Fatal(err)
	}
	view := fmt.Sprintf(`{"workspace":%q,"session_id":"session","revision":3,"head_run_id":"source","policy":{"after_run_id":"source","paused":false},"items":[{"id":"job","request":%s,"state":"waiting"}],"future":9007199254740993}`, key.Workspace, reqJSON)
	event := fmt.Sprintf(`{"version":1,"revision":4,"time":"2026-11-07T12:00:00Z","key":%s,"kind":"hold","hold":"required question is waiting for an answer","future":9007199254740993}`, keyJSON)
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("workspace") != key.Workspace || r.URL.Query().Get("session_id") != key.SessionID {
			t.Error("queue scope changed")
		}
		switch r.URL.Path {
		case "/v1/queues":
			sendJSON(t, w, view)
		case "/v1/queues/events":
			sendJSON(t, w, event)
		default:
			t.Errorf("unexpected operation %s", r.URL)
			w.WriteHeader(404)
		}
	})
	out, err := h.run(bounded(t), "queue", "get", "--workspace", key.Workspace, "--session", key.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, out, view)
	out, err = h.run(bounded(t), "queue", "events", "--workspace", key.Workspace, "--session", key.SessionID, "--after", "3")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, out, event)
	if _, err := client.New(h.socket).QueueEvents(bounded(t), key, 2, func(protocol.QueueEvent) error {
		t.Error("gap reached the consumer")
		return nil
	}); !errors.Is(err, protocol.ErrProtocol) {
		t.Fatalf("event gap accepted: %v", err)
	}
}
