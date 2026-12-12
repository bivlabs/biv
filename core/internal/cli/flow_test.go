package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/client"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func send(t *testing.T, w http.ResponseWriter, values ...string) {
	t.Helper()
	w.Header().Set("Content-Type", "text/event-stream")
	for _, value := range values {
		if _, err := fmt.Fprintf(w, "data: %s\n\n", value); err != nil {
			t.Error(err)
			return
		}
	}
	if err := http.NewResponseController(w).Flush(); err != nil {
		t.Error(err)
	}
}

func TestCLIConnectsTheDirectAuthRoutesAndRefusesTheClaudeSubscription(t *testing.T) {
	for _, name := range []provider.Name{provider.OpenAI, provider.Anthropic} {
		for _, mode := range []provider.AuthMode{provider.APIKey, provider.OAuth} {
			t.Run(string(name)+"/"+string(mode), func(t *testing.T) {
				workspace := t.TempDir()
				var calls atomic.Int32
				h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
						return
					}
					round := calls.Add(1)
					resultType := "function_call_output"
					if name == provider.Anthropic {
						resultType = "tool_result"
					}
					if round == 2 && !strings.Contains(string(body), resultType) {
						http.Error(w, "missing actual tool result", http.StatusBadRequest)
						return
					}
					if name == provider.OpenAI {
						if round == 1 {
							send(t, w, `{"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","id":"fc","call_id":"c","name":"write_file","arguments":"{\"path\":\"result.txt\",\"content\":\"built\"}"}]}}`)
						} else {
							send(t, w, `{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"Built."}]}],"usage":{"input_tokens":4,"output_tokens":2}}}`)
						}
						return
					}
					send(t, w, `{"type":"message_start","message":{"usage":{"input_tokens":4,"output_tokens":0}}}`)
					if round == 1 {
						send(t, w,
							`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"c","name":"write_file","input":{"path":"result.txt","content":"built"}}}`,
							`{"type":"content_block_stop","index":0}`,
							`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":2}}`)
					} else {
						send(t, w,
							`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"Built."}}`,
							`{"type":"content_block_stop","index":0}`,
							`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`)
					}
					send(t, w, `{"type":"message_stop"}`)
				})
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				output, err := h.run(ctx, "run", "--provider", string(name), "--auth", string(mode),
					"--model", "fixture", "--workspace", workspace, "--prompt", "Build the result.", "--allow-write")
				if name == provider.Anthropic && mode == provider.OAuth {
					var refused *client.HTTPError
					if !errors.As(err, &refused) || refused.Code != "claude_code_route_off" || calls.Load() != 0 {
						t.Fatalf("the Claude subscription was not refused before any request: %v calls=%d", err, calls.Load())
					}
					return
				}
				if err != nil {
					t.Fatalf("CLI run failed: %v\n%s", err, output)
				}
				content, err := os.ReadFile(filepath.Join(workspace, "result.txt"))
				if err != nil || string(content) != "built" || calls.Load() != 2 {
					t.Fatalf("tool loop failed: %q calls=%d err=%v", content, calls.Load(), err)
				}
				lines := strings.Split(strings.TrimSpace(string(output)), "\n")
				var last core.Event
				if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil {
					t.Fatal(err)
				}
				if last.Run == nil || last.Run.State != core.Completed {
					t.Fatalf("CLI did not finish with a completed run: %+v", last)
				}
			})
		}
	}
}
