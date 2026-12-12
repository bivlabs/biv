package cli_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestUnifiedWorkUsesSelectedGrantsAndProgramIntent(t *testing.T) {
	hash := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name         string
		flags        []string
		tasks, turns int
		mode         string
		write, exec  bool
	}{
		{"direct", nil, 4, 128, "work", true, true},
		{"pinned continuation", []string{"--session=saved", "--intent=original", "--intent-revision=3", "--intent-sha256=" + hash}, 4, 128, "work", true, true},
		{"no children", []string{"--max-tasks=0"}, 0, 0, "work", true, true},
		{"zero pool", []string{"--task-turns=0"}, 4, 0, "work", true, true},
		{"smaller pool", []string{"--task-turns=2"}, 4, 2, "work", true, true},
		{"explicit limits", []string{"--max-tasks=2", "--task-turns=3"}, 2, 3, "work", true, true},
		{"no writes", []string{"--allow-write=false"}, 4, 128, "work", false, true},
		{"no commands", []string{"--allow-exec=false"}, 4, 128, "work", true, false},
		{"plan investigation", []string{"--plan"}, 0, 0, "plan", false, true},
		{"plan without commands", []string{"--plan", "--allow-exec=false"}, 0, 0, "plan", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			received := make(chan protocol.Request, 1)
			prompt := "  Inspect the migration, keeping the public interface.  "
			if tc.name == "direct" {
				prompt += strings.Repeat("x", 65<<10)
			}
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/memory/controls":
					q := r.URL.Query()
					if err := json.NewEncoder(w).Encode(map[string]any{"workspace": q.Get("workspace"), "session_id": q.Get("session_id"),
						"mode": "off", "memory_scope": "", "revision": 3, "observed": "recorded", "time": "2026-11-24T06:00:00Z"}); err != nil {
						t.Error(err)
					}
				case "POST /v1/runs":
					var req protocol.Request
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
					}
					received <- req
					if err := json.NewEncoder(w).Encode(map[string]any{"id": "direct", "session_id": "direct", "state": "running", "sequence": 1, "request": req}); err != nil {
						t.Error(err)
					}
				default:
					t.Errorf("unexpected operation: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			})
			args := []string{"run", "--model-slot", "work", "--prompt", prompt, "--workspace", t.TempDir(),
				"--request-id", "direct", "--retries=0", "--memory=off", "--research=false", "--approval-policy=ask", "--detach"}
			if _, err := h.run(bounded(t), append(args, tc.flags...)...); err != nil {
				t.Fatal(err)
			}
			req := <-received
			if req.Mode != tc.mode || req.AllowWrite != tc.write || req.AllowExec != tc.exec ||
				req.Investigation != (tc.mode == "plan" && tc.exec) || req.AllowMemoryWrite || req.ApprovalPolicy != "ask" {
				t.Fatalf("wrong mode/grants: mode %s, write %t, exec %t, investigation %t, memory write %t, approval %s",
					req.Mode, req.AllowWrite, req.AllowExec, req.Investigation, req.AllowMemoryWrite, req.ApprovalPolicy)
			}
			if req.MaxTasks != tc.tasks || req.TaskTurns != tc.turns {
				t.Fatalf("child limits = %d/%d, want %d/%d", req.MaxTasks, req.TaskTurns, tc.tasks, tc.turns)
			}
			policy := protocol.UnifiedWorkInstructions()
			if tc.mode == "plan" {
				policy = protocol.UnifiedPlanInstructions()
			}
			if !strings.Contains(req.Instructions, policy) || req.Prompt != prompt || req.OwnerInput != nil || req.Evidence != nil || req.Goal != nil {
				t.Fatal("run must carry unified instructions and the exact program input without human attribution, automatic evidence or a goal")
			}
			if tc.name == "pinned continuation" {
				if req.SessionID != "saved" || req.Intent == nil || *req.Intent != (protocol.IntentReference{ID: "original", Revision: 3, SHA256: hash}) {
					t.Fatalf("lost selected session or intent: %q %+v", req.SessionID, req.Intent)
				}
			} else if req.Intent != nil {
				t.Fatal("CLI invented an intent pin")
			}
			if req.ModelSlot != "work" || req.Provider != "" || req.Model != "" || req.Auth != "" || req.AllowRouteChange ||
				req.RequestID != "direct" || req.MaxRetries != 0 || req.MemoryScope != "" || req.MemoryQuery != "" || req.Research {
				t.Fatal("run changed the selected route, retry identity, memory or research grants")
			}
		})
	}
}

func TestUnifiedWorkPlanRefusesWiderGrantsBeforeAnyRequest(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flags []string
		exit  int
	}{
		{"plan cannot write", []string{"--plan", "--allow-write"}, cli.ExitUsage},
		{"plan cannot update memory", []string{"--plan", "--allow-memory-write"}, cli.ExitUsage},
		{"plan cannot build from a proposal", []string{"--plan", "--from-plan=old"}, cli.ExitUsage},
		{"plan cannot replace a comparison", []string{"--plan", "--compare-run=old", "--compare-through=1"}, cli.ExitUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				http.Error(w, "unexpected request", http.StatusTeapot)
			})
			args := append(slices.Clone(runArgs), "--detach")
			_, err := h.run(bounded(t), append(args, tc.flags...)...)
			if cli.ExitCode(err) != tc.exit || calls.Load() != 0 {
				t.Fatalf("exit %d, requests %d, want %d and none: %v", cli.ExitCode(err), calls.Load(), tc.exit, err)
			}
		})
	}
}
