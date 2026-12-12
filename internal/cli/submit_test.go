package cli_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestSubmitMapsV1RequestAndPreservesCompleteReceipt(t *testing.T) {
	for _, provider := range []string{"openai", "anthropic"} {
		for _, auth := range []string{"api-key", "oauth"} {
			t.Run(provider+"/"+auth, func(t *testing.T) {
				workspace := t.TempDir()
				receipts := make(chan string, 1)
				received := make(chan map[string]json.RawMessage, 1)
				var calls atomic.Int32
				h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if r.Method != http.MethodPost || r.URL.Path != "/v1/runs" ||
						r.Header.Get("Content-Type") != "application/json" {
						t.Errorf("unexpected submission: %s %s %s", r.Method, r.URL, r.Header.Get("Content-Type"))
					}
					body, err := io.ReadAll(r.Body)
					var request map[string]json.RawMessage
					if err != nil || json.Unmarshal(body, &request) != nil {
						t.Error(err)
					}
					received <- request
					receipt := `{"id":"run_1","session_id":"session_2","session_index":3,"state":"running",` +
						`"request":{"opaque":{"integer":9007199254740993},` + string(body[1:]) + `,"created_at":"2026-11-05T00:00:00Z",` +
						`"updated_at":"2026-11-05T00:00:01Z","sequence":4,"extension":{"native":"<signature>"}}`
					receipts <- receipt
					w.WriteHeader(http.StatusAccepted)
					sendJSON(t, w, receipt)
				})
				output, err := h.run(bounded(t), "run", "--provider", provider, "--auth", auth,
					"--model", "explicit-model", "--workspace", workspace, "--prompt", "task",
					"--session", "session_2", "--request-id", "request_3", "--allow-write",
					"--allow-exec", "--max-turns", "7", "--max-tokens", "321", "--timeout", "43", "--detach")
				if err != nil {
					t.Fatal(err)
				}
				if calls.Load() != 1 {
					t.Fatalf("detach made %d calls", calls.Load())
				}
				equalJSON(t, output, <-receipts)
				request := <-received
				var instructions string
				if err := json.Unmarshal(request["instructions"], &instructions); err != nil || instructions == "" {
					t.Fatalf("application instructions were not sent: %v", err)
				}
				browser := protocol.DefaultBrowser("work", true)
				if instructions != protocol.UnifiedWorkInstructions()+protocol.BrowserInstructions("work", true, browser)+
					"\n\n"+protocol.WorkDispositionInstructions {
					t.Error("CLI and shared Work instructions differ")
				}
				delete(request, "instructions")
				selection, err := json.Marshal(browser)
				if err != nil {
					t.Fatal(err)
				}
				wantJSON := fmt.Sprintf(`{"request_id":"request_3","session_id":"session_2","provider":%q,
					"auth":%q,"model":"explicit-model","prompt":"task","workspace":%q,"mode":"work",
					"allow_write":true,"allow_exec":true,"max_turns":7,"max_tokens":321,"timeout_seconds":43,
					"max_retries":5,"memory_scope":"all","memory_query":"task","max_tasks":4,"task_turns":128,
					"approval_policy":"guarded","unattended":true,"end_processes_with_run":true,
					"work_disposition":{"version":1},"browser":%s}`,
					provider, auth, workspace, selection)
				var want map[string]json.RawMessage
				if err := json.Unmarshal([]byte(wantJSON), &want); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(request, want) {
					t.Errorf("wire request mismatch:\ngot %s\nwant %s", request, want)
				}
			})
		}
	}
}

func TestPlanMapsReadOnlyPolicyAndStdinPrompt(t *testing.T) {
	received := make(chan map[string]json.RawMessage, 1)
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/runs" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		var request map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		received <- request
		w.WriteHeader(http.StatusAccepted)
		sendJSON(t, w, `{"id":"recce_1","state":"running","sequence":1}`)
	})
	_, err := h.run(bounded(t), "plan", "--provider", "openai", "--auth", "oauth",
		"--model", "chosen", "--prompt-stdin", "--workspace", ".", "--detach")
	if err != nil {
		t.Fatal(err)
	}
	request := <-received
	for key, want := range map[string]string{
		"mode": `"plan"`, "prompt": `"stdin task"`, "allow_write": "false", "investigation": "true",
		"allow_exec": "true", "max_turns": "0", "max_tokens": "0", "timeout_seconds": "0",
	} {
		if string(request[key]) != want {
			t.Errorf("%s = %s, want %s", key, request[key], want)
		}
	}
	var instructions string
	if err := json.Unmarshal(request["instructions"], &instructions); err != nil ||
		!strings.HasPrefix(instructions, protocol.AgentInvestigationInstructions()) {
		t.Fatalf("CLI Plan did not use the investigation instructions: %v", err)
	}
	var workspace, id string
	if err := json.Unmarshal(request["workspace"], &workspace); err != nil || !filepath.IsAbs(workspace) {
		t.Errorf("workspace was not resolved: %q, %v", workspace, err)
	}
	if err := json.Unmarshal(request["request_id"], &id); err != nil || id == "" {
		t.Errorf("missing caller request ID: %q, %v", id, err)
	}
	if _, exists := request["session_id"]; exists {
		t.Error("empty session must be omitted")
	}
}

func TestPlanInvestigatesWithCommandsAndHonorsRestrictions(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra []string
		exec  bool
	}{
		{"by default", nil, true},
		{"explicitly enabled", []string{"--allow-exec"}, true},
		{"explicitly restricted", []string{"--allow-exec=false"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var received protocol.Request
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/runs" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
					return
				}
				if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
					t.Error(err)
				}
				w.WriteHeader(http.StatusAccepted)
				sendJSON(t, w, `{"id":"inspect","state":"running","sequence":1}`)
			})
			args := []string{"plan", "--provider", "openai", "--auth", "oauth", "--model", "chosen",
				"--prompt", "Inspect the connected device", "--workspace", t.TempDir(), "--detach"}
			if _, err := h.run(bounded(t), append(args, tc.extra...)...); err != nil {
				t.Fatal(err)
			}
			if received.Investigation != tc.exec || received.AllowExec != tc.exec ||
				received.AllowWrite || received.AllowMemoryWrite || received.Mode != "plan" {
				t.Fatalf("CLI investigation grants changed: %+v", received)
			}
			if err := received.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestInvalidSubmissionNeverReachesRuntime(t *testing.T) {
	cases := []struct {
		name    string
		command string
		extra   []string
	}{
		{"plan write", "plan", []string{"--allow-write"}},
		{"plan write and exec", "plan", []string{"--allow-write", "--allow-exec"}},
		{"plan memory write", "plan", []string{"--memory", "workspace", "--allow-memory-write"}},
		{"plan from plan", "plan", []string{"--from-plan", "source"}},
		{"invalid plan ID", "run", []string{"--from-plan", "../source"}},
		{"provider missing", "run", []string{"--provider", ""}},
		{"provider unknown", "run", []string{"--provider", "other"}},
		{"auth missing", "run", []string{"--auth", ""}},
		{"auth unknown", "run", []string{"--auth", "implicit"}},
		{"model missing", "run", []string{"--model", ""}},
		{"prompt missing", "run", []string{"--prompt", " "}},
		{"stdin conflict", "run", []string{"--prompt-stdin"}},
		{"turns low", "run", []string{"--max-turns", "-1"}},
		{"turns high", "run", []string{"--max-turns", "1001"}},
		{"tokens low", "run", []string{"--max-tokens", "-1"}},
		{"tokens high", "run", []string{"--max-tokens", "1048577"}},
		{"timeout low", "run", []string{"--timeout", "-1"}},
		{"timeout high", "run", []string{"--timeout", "86401"}},
		{"request ID", "run", []string{"--request-id", "../other"}},
		{"session ID", "run", []string{"--session", "invalid/session"}},
		{"cache unknown", "run", []string{"--cache", "unknown"}},
		{"context bytes low", "run", []string{"--context-bytes", "1023"}},
		{"context bytes high", "run", []string{"--context-bytes", "4194305"}},
		{"compact without session", "run", []string{"--compact"}},
		{"compact threshold negative", "run", []string{"--compact-at-tokens", "-1"}},
		{"compact threshold high", "run", []string{"--compact-at-tokens", "1073741825"}},
		{"summary output negative", "run", []string{"--compaction-max-tokens", "-1"}},
		{"summary output high", "run", []string{"--compaction-max-tokens", "65537"}},
		{"window negative", "run", []string{"--context-window-tokens", "-1"}},
		{"window high", "run", []string{"--context-window-tokens", "1073741825"}},
		{"window exhausted by output", "run", []string{"--max-tokens", "4096", "--context-window-tokens", "4096"}},
		{"window exhausted by margin", "run", []string{"--max-tokens", "4096", "--context-window-tokens", "5000", "--context-margin-tokens", "904"}},
		{"margin without window", "run", []string{"--context-margin-tokens", "1"}},
		{"margin negative", "run", []string{"--model-limits", "--context-margin-tokens", "-1"}},
		{"margin high", "run", []string{"--model-limits", "--context-margin-tokens", "1073741825"}},
		{"retry negative", "run", []string{"--retries", "-1"}},
		{"retry high", "run", []string{"--retries", "6"}},
		{"tasks negative", "run", []string{"--max-tasks", "-1", "--task-turns", "2"}},
		{"tasks high", "run", []string{"--max-tasks", "17", "--task-turns", "2"}},
		{"pool without tasks", "plan", []string{"--task-turns", "2"}},
		{"pool negative", "run", []string{"--max-tasks", "1", "--task-turns", "-1"}},
		{"pool high", "run", []string{"--max-tasks", "1", "--task-turns", "257"}},
		{"memory unknown", "run", []string{"--memory", "unknown"}},
		{"memory write without scope", "run", []string{"--memory", "off", "--allow-memory-write"}},
		{"memory empty", "run", []string{"--memory", ""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				http.Error(w, `{"error":"must not submit"}`, http.StatusInternalServerError)
			})
			args := []string{tc.command, "--provider", "openai", "--auth", "oauth",
				"--model", "chosen", "--prompt", "task", "--detach"}
			output, err := h.run(bounded(t), append(args, tc.extra...)...)
			if err == nil || len(output) != 0 || calls.Load() != 0 {
				t.Fatalf("invalid input escaped: err=%v output=%s calls=%d", err, output, calls.Load())
			}
		})
	}
}
