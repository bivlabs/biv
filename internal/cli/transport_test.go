package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestHTTPFailuresRetainStatusAndDoNotFollowOrRetry(t *testing.T) {
	for _, status := range []int{400, 404, 409, 500, 503} {
		for _, action := range []string{"run", "status", "attach", "cancel"} {
			t.Run(fmt.Sprintf("%d/%s", status, action), func(t *testing.T) {
				var calls atomic.Int32
				h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					w.WriteHeader(status)
					sendJSON(t, w, `{"error":"fixture failure"}`)
				})
				args := []string{action, "r"}
				if action == "run" {
					args = []string{"run", "--provider", "anthropic", "--auth", "api-key",
						"--model", "chosen", "--prompt", "task"}
				}
				output, err := h.run(bounded(t), args...)
				var failure *client.HTTPError
				if !errors.As(err, &failure) || failure.Status != status || failure.Message != "fixture failure" {
					t.Fatalf("HTTP failure lost: %v", err)
				}
				if len(output) != 0 || calls.Load() != 1 {
					t.Fatalf("failed operation emitted output or retried: %s, calls=%d", output, calls.Load())
				}
			})
		}
	}
}

func TestEventsRejectCorruptStreamsAndRetainConsumedCursor(t *testing.T) {
	for _, tc := range []struct {
		name   string
		second string
	}{
		{"duplicate", `{"sequence":8,"run_id":"r","kind":"text_delta"}`},
		{"backward", `{"sequence":7,"run_id":"r","kind":"text_delta"}`},
		{"gap", `{"sequence":10,"run_id":"r","kind":"text_delta"}`},
		{"different run", `{"sequence":9,"run_id":"other","kind":"text_delta"}`},
		{"truncated JSON", `{"sequence":9,"run_id":"r"`},
		{"missing identity", `{"sequence":9,"kind":"text_delta"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.RawQuery != "after=7" {
					t.Errorf("lost requested cursor: %s", r.URL)
				}
				sendJSON(t, w, "{\"sequence\":8,\"run_id\":\"r\",\"kind\":\"future_event\"}\n"+tc.second)
			})
			var consumed []uint64
			cursor, err := client.New(h.socket).Events(bounded(t), "r", 7, func(event protocol.Event) error {
				consumed = append(consumed, event.Sequence)
				return nil
			})
			if err == nil || cursor != 8 || len(consumed) != 1 || consumed[0] != 8 {
				t.Fatalf("corrupt stream accepted: cursor=%d consumed=%v err=%v", cursor, consumed, err)
			}
		})
	}
}

func TestFailedConsumerDoesNotAdvanceCursor(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		sendJSON(t, w, "{\"sequence\":6,\"run_id\":\"r\",\"kind\":\"text_delta\"}\n")
	})
	closed := errors.New("output closed")
	cursor, err := client.New(h.socket).Events(bounded(t), "r", 5, func(protocol.Event) error {
		return closed
	})
	if !errors.Is(err, closed) || cursor != 5 {
		t.Fatalf("undelivered event was acknowledged: cursor=%d err=%v", cursor, err)
	}
}

func TestServerCannotRedirectClientToAdministration(t *testing.T) {
	var calls atomic.Int32
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Location", "/v1/shutdown")
		w.WriteHeader(http.StatusTemporaryRedirect)
	})
	_, err := h.run(bounded(t), "cancel", "r")
	var failure *client.HTTPError
	if !errors.As(err, &failure) || failure.Status != http.StatusTemporaryRedirect || calls.Load() != 1 {
		t.Fatalf("redirect followed or hidden: calls=%d err=%v", calls.Load(), err)
	}
}

func TestInvalidSnapshotsNeverBecomeSuccess(t *testing.T) {
	for _, body := range []string{
		`{"id":"other","state":"completed","sequence":1}`,
		`{"id":"r","state":"unknown","sequence":1}`,
		`{"id":"r","sequence":1}`,
		`null`,
		`{"id":"r","state":"completed","sequence":1} {}`,
		`{"id":"r","state":"completed"`,
	} {
		t.Run(body, func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				sendJSON(t, w, body)
			})
			output, err := h.run(bounded(t), "status", "r")
			if err == nil || len(output) != 0 {
				t.Fatalf("invalid snapshot accepted: %s, %v", output, err)
			}
		})
	}
}

func TestInstructionsAndPromptSizeBoundary(t *testing.T) {
	for _, tc := range []struct {
		name         string
		instructions int
		prompt       int
		valid        bool
	}{
		{"maximum", 64 << 10, 1 << 20, true},
		{"instructions too large", (64 << 10) + 1, 1, false},
		{"prompt too large", 1, (1 << 20) + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var payload struct {
					Prompt       string `json:"prompt"`
					Instructions string `json:"instructions"`
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
				if len(payload.Prompt) != tc.prompt || len(payload.Instructions) != tc.instructions {
					t.Errorf("payload size changed: prompt=%d instructions=%d", len(payload.Prompt), len(payload.Instructions))
				}
				w.WriteHeader(http.StatusAccepted)
				sendJSON(t, w, `{"id":"r","state":"running","sequence":1}`)
			})
			_, err := client.New(h.socket).Submit(bounded(t), protocol.Request{
				RequestID: "request", Provider: "openai", Auth: "oauth", Model: "explicit",
				Prompt: strings.Repeat("p", tc.prompt), Instructions: strings.Repeat("i", tc.instructions),
				Workspace: t.TempDir(), Mode: "work", MaxTurns: 1, MaxTokens: 1, Timeout: 1,
			})
			if tc.valid {
				if err != nil || calls.Load() != 1 {
					t.Fatalf("valid boundary rejected: calls=%d err=%v", calls.Load(), err)
				}
			} else if !errors.Is(err, protocol.ErrInvalid) || calls.Load() != 0 {
				t.Fatalf("oversized request sent: calls=%d err=%v", calls.Load(), err)
			}
		})
	}
}
