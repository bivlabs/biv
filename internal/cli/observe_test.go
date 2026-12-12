package cli_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
)

func TestAttachPreservesNativeEventsAndCursor(t *testing.T) {
	const event = `{"sequence":9007199254740994,"run_id":"r","kind":"future_native","time":"2026-11-05T00:00:00Z",` +
		`"message":{"native":[{"signature":"opaque","reasoning":{"n":9007199254740993}}]},` +
		`"usage":{"new_counter":17},"tool_call":{"args":"{}"},"unknown":["keep",null,true]}`
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method: %s", r.Method)
		}
		switch r.URL.Path {
		case "/v1/runs/r/events":
			if r.URL.RawQuery != "after=9007199254740993" {
				t.Errorf("cursor changed: %s", r.URL.RawQuery)
			}
			sendJSON(t, w, event+"\n")
		case "/v1/runs/r":
			sendJSON(t, w, `{"id":"r","state":"completed","sequence":9007199254740994}`)
		default:
			t.Errorf("unexpected route: %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	output, err := h.run(bounded(t), "attach", "--after", "9007199254740993", "r")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output, event)
}

func TestQueriesPreserveOutcomesAndFollowFailsWithoutCompletion(t *testing.T) {
	for _, state := range []string{"running", "completed", "failed", "cancelled", "interrupted"} {
		for _, action := range []string{"status", "list", "attach", "detach", "run"} {
			t.Run(state+"/"+action, func(t *testing.T) {
				receipt := fmt.Sprintf(`{"id":"r","state":%q,"sequence":1,"error":"reason","future":{"n":9007199254740993}}`, state)
				admitted := receipt
				h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/v1/runs":
						if r.Method == http.MethodPost {
							body, err := io.ReadAll(r.Body)
							if err != nil {
								t.Error(err)
							}
							admitted = strings.TrimSuffix(receipt, "}") + `,"request":` + string(body) + "}"
							w.WriteHeader(http.StatusAccepted)
							sendJSON(t, w, admitted)
						} else {
							sendJSON(t, w, "["+receipt+"]")
						}
					case "/v1/runs/r":
						sendJSON(t, w, receipt)
					case "/v1/runs/r/events":
						sendJSON(t, w, `{"sequence":1,"run_id":"r","kind":"state","run":`+receipt+"}\n")
					default:
						t.Errorf("unexpected route: %s", r.URL)
						w.WriteHeader(http.StatusNotFound)
					}
				})
				args := []string{action, "r"}
				switch action {
				case "list":
					args = []string{"status"}
				case "detach", "run":
					args = []string{"run", "--provider", "openai", "--auth", "oauth",
						"--model", "chosen", "--prompt", "task"}
					if action == "detach" {
						args = append(args, "--detach")
					}
				}
				output, err := h.run(bounded(t), args...)
				wantError := state != "completed" && (action == "attach" || action == "run")
				if wantError {
					var runErr *cli.RunError
					if !errors.As(err, &runErr) || string(runErr.State) != state {
						t.Fatalf("terminal outcome lost: %v", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
				switch action {
				case "list":
					equalJSON(t, output, "["+receipt+"]")
				case "status":
					equalJSON(t, output, receipt)
				case "detach":
					equalJSON(t, output, admitted)
				case "run":
					lines := strings.Split(strings.TrimSpace(string(output)), "\n")
					if len(lines) != 2 {
						t.Fatalf("run must emit receipt then event: %s", output)
					}
					equalJSON(t, []byte(lines[0]), admitted)
					equalJSON(t, []byte(lines[1]), `{"sequence":1,"run_id":"r","kind":"state","run":`+receipt+`}`)
				}
			})
		}
	}
}

func TestFollowRejectsEOFBeforeFinalSequence(t *testing.T) {
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/events") {
			sendJSON(t, w, "{\"sequence\":1,\"run_id\":\"r\",\"kind\":\"text_delta\"}\n")
			return
		}
		sendJSON(t, w, `{"id":"r","state":"completed","sequence":2}`)
	})
	_, err := h.run(bounded(t), "attach", "r")
	if err == nil {
		t.Fatal("lost final event was reported as success")
	}
}

func TestDisconnectNeverCancelsAndCancelIsExplicit(t *testing.T) {
	started := make(chan struct{})
	disconnected := make(chan struct{})
	var cancellations atomic.Int32
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/runs/r/events":
			w.Header().Set("Content-Type", "application/x-ndjson")
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Error(err)
			}
			close(started)
			<-r.Context().Done()
			close(disconnected)
		case "/v1/runs/r/cancel":
			if r.Method != http.MethodPost {
				t.Errorf("cancel method: %s", r.Method)
			}
			cancellations.Add(1)
			w.WriteHeader(http.StatusAccepted)
			sendJSON(t, w, `{}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	ctx := bounded(t)
	attachCtx, disconnect := context.WithCancel(ctx)
	defer disconnect()
	done := make(chan error, 1)
	go func() {
		_, err := h.run(attachCtx, "attach", "r")
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("attach did not connect")
	}
	disconnect()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("disconnect error: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("attach did not stop")
	}
	select {
	case <-disconnected:
	case <-ctx.Done():
		t.Fatal("observer connection stayed open")
	}
	if cancellations.Load() != 0 {
		t.Fatal("disconnect cancelled the run")
	}
	if _, err := h.run(ctx, "cancel", "r"); err != nil {
		t.Fatal(err)
	}
	if cancellations.Load() != 1 {
		t.Fatalf("explicit cancellation count = %d", cancellations.Load())
	}
}
