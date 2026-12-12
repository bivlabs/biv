package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
)

func TestSteerReceiptIsIdempotentAndPreventsPrematureCompletion(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		if requests.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		} else if strings.Count(string(body), "new-direction-42") != 1 {
			http.Error(w, "instruction missing or duplicated", http.StatusBadRequest)
			return
		}
		send(t, w, `{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"done"}]}]}}`)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	out, err := h.run(ctx, "run", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
		"--workspace", t.TempDir(), "--prompt", "initial", "--max-turns", "2", "--detach")
	if err != nil {
		t.Fatal(err)
	}
	var run core.Run
	if err := json.Unmarshal(out, &run); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("generation did not start")
	}
	args := []string{"steer", "--request-id", "instruction-one", "--text", "new-direction-42", string(run.ID)}
	first, err := h.run(ctx, args...)
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.run(ctx, args...)
	if err != nil || string(first) != string(second) {
		t.Fatalf("instruction receipt changed: %s %s %v", first, second, err)
	}
	if _, err := h.engine.Steer(ctx, run.ID, core.Instruction{RequestID: "instruction-one", Text: "changed"}); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("changed duplicate accepted: %v", err)
	}
	close(release)
	if _, err := h.run(ctx, "attach", string(run.ID)); err != nil {
		t.Fatal(err)
	}
	final, events, _, err := h.engine.Snapshot(run.ID, 0)
	if err != nil || final.State != core.Completed || requests.Load() != 2 {
		t.Fatalf("accepted input was lost at settlement: %+v requests=%d err=%v", final, requests.Load(), err)
	}
	queued, applied := 0, 0
	for _, event := range events {
		switch event.Kind {
		case "instruction_queued":
			queued++
		case "instruction_applied":
			applied++
		}
	}
	if queued != 1 || applied != 1 {
		t.Fatalf("input duplicated in the durable transcript: queued=%d applied=%d", queued, applied)
	}
	if _, err := h.engine.Steer(ctx, run.ID, core.Instruction{RequestID: "too-late", Text: "late"}); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("terminal run accepted new work: %v", err)
	}
}
