package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestReasoningCLIRecordsExactChoiceAndRejectsIgnoredSettings(t *testing.T) {
	for _, drop := range []bool{false, true} {
		t.Run(fmt.Sprint(drop), func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				var req protocol.Request
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				if req.MaxTokens != 0 || req.Reasoning != (protocol.Reasoning{Effort: "high", Thinking: "enabled", BudgetTokens: 1024}) {
					t.Errorf("CLI changed selected reasoning: %+v", req.Reasoning)
				}
				if drop {
					req.Reasoning = protocol.Reasoning{}
				}
				body, err := json.Marshal(req)
				if err != nil {
					t.Error(err)
					return
				}
				sendJSON(t, w, `{"id":"reasoning-run","state":"running","sequence":1,"request":`+string(body)+`,"future":9007199254740993}`)
			})
			_, err := h.run(bounded(t), "plan", "--provider", "anthropic", "--auth", "oauth",
				"--model", "selected", "--prompt", "hello", "--effort", "high", "--thinking", "enabled",
				"--thinking-budget", "1024", "--detach")
			if drop {
				if !errors.Is(err, protocol.ErrProtocol) {
					t.Fatalf("ignored settings accepted: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}
