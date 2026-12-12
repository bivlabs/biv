package cli_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
)

func TestCLIDelegatesMessagesWaitsAndReplaysFullChildReceipt(t *testing.T) {
	parentGate, childGate := make(chan struct{}), make(chan struct{})
	childStarted := make(chan struct{})
	var childCalls atomic.Int32
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Input []struct {
				Role    string `json:"role"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if len(body.Input) == 0 || len(body.Input[0].Content) == 0 {
			http.Error(w, "missing input", http.StatusBadRequest)
			return
		}
		text := "parent-complete"
		if body.Input[0].Content[0].Text == "child-cli" {
			if childCalls.Add(1) == 1 {
				close(childStarted)
				select {
				case <-childGate:
				case <-r.Context().Done():
					return
				}
				text = "child-draft"
			} else {
				last := body.Input[len(body.Input)-1]
				if len(last.Content) == 0 || !strings.Contains(last.Content[0].Text, "cli-update") {
					http.Error(w, "missing peer input", http.StatusBadRequest)
					return
				}
				text = "child-complete"
			}
		} else {
			select {
			case <-parentGate:
			case <-r.Context().Done():
				return
			}
		}
		send(t, w, `{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"`+text+`"}]}]}}`)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	data, err := h.run(ctx, "run", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
		"--workspace", t.TempDir(), "--prompt", "parent-cli", "--max-turns", "3", "--max-tokens", "100",
		"--max-tasks", "1", "--task-turns", "2", "--timeout", "10", "--detach")
	if err != nil {
		t.Fatal(err)
	}
	var parent core.Run
	if err := json.Unmarshal(data, &parent); err != nil {
		t.Fatal(err)
	}
	data, err = h.run(ctx, "task", "spawn", "--run-id", string(parent.ID), "--request-id", "child-cli",
		"--prompt", "child-cli", "--max-turns", "2", "--max-tokens", "64", "--timeout", "10")
	if err != nil {
		t.Fatal(err)
	}
	var child core.Run
	if err := json.Unmarshal(data, &child); err != nil {
		t.Fatal(err)
	}
	select {
	case <-childStarted:
	case <-ctx.Done():
		t.Fatal("child did not reach the real provider transport")
	}
	if _, err := h.run(ctx, "task", "send", "--run-id", string(parent.ID), "--request-id", "update",
		"--text", "cli-update", string(child.ID)); err != nil {
		t.Fatal(err)
	}
	close(childGate)
	data, err = h.run(ctx, "task", "wait", "--run-id", string(parent.ID), string(child.ID))
	if err != nil {
		t.Fatal(err)
	}
	var result core.TaskResult
	if err := json.Unmarshal(data, &result); err != nil || result.Run.ID != child.ID ||
		result.Run.ParentRunID != parent.ID || result.Output != "child-complete" || childCalls.Load() != 2 {
		t.Fatalf("delegated CLI receipt or output lost: %+v %v", result, err)
	}
	close(parentGate)
	if _, err := h.run(ctx, "attach", string(parent.ID)); err != nil {
		t.Fatal(err)
	}
}
