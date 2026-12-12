package cli_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestMemoryModeReachesItsSessionBoundaryBeforeTheRun(t *testing.T) {
	for _, session := range []string{"", "S1"} {
		t.Run("session-"+session, func(t *testing.T) {
			var submitted []protocol.Request
			var changes []protocol.MemoryControlChange
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/memory/controls":
					if r.Method == http.MethodGet {
						sendJSON(t, w, `{"workspace":"/work","session_id":"S1","mode":"on","memory_scope":"workspace","revision":3,"observed":"recorded","time":"2026-11-24T06:00:00Z"}`)
						return
					}
					var change protocol.MemoryControlChange
					if err := json.NewDecoder(r.Body).Decode(&change); err != nil {
						t.Fatal(err)
					}
					changes = append(changes, change)
					json.NewEncoder(w).Encode(map[string]any{"workspace": "/work", "session_id": "S1", "mode": "off",
						"memory_scope": "workspace", "revision": 4, "observed": "recorded", "time": "2026-11-24T06:01:00Z",
						"request_id": change.RequestID, "expected_revision": change.ExpectedRevision})
				case "/v1/runs":
					var req protocol.Request
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Fatal(err)
					}
					if session != "" && len(changes) != 1 {
						t.Error("run arrived before the policy receipt")
					}
					submitted = append(submitted, req)
					id := session
					if id == "" {
						id = "new-run"
					}
					json.NewEncoder(w).Encode(map[string]any{"id": "new-run", "session_id": id, "state": "running", "request": req})
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			})
			_, err := h.run(bounded(t), "run", "--workspace", "/work", "--session", session,
				"--provider", "openai", "--auth", "oauth", "--model", "fixture", "--prompt", "task",
				"--request-id", "mode-run", "--memory-mode", "off", "--memory", "workspace", "--allow-exec=false", "--detach")
			if err != nil || len(submitted) != 1 {
				t.Fatalf("mode submission: %+v %v", submitted, err)
			}
			want := protocol.MemoryModeOff
			if session != "" {
				want = ""
				if len(changes) != 1 || changes[0].ExpectedRevision != 3 || changes[0].RequestID != "mode-run" || changes[0].Mode != protocol.MemoryModeOff {
					t.Fatalf("control changed identity or revision: %+v", changes)
				}
			}
			if submitted[0].MemoryMode != want || submitted[0].MemoryScope != "workspace" || submitted[0].AllowMemoryWrite {
				t.Fatalf("mode changed scope or grants: %+v", submitted[0])
			}
		})
	}
}

func TestOptInControlsReachTheV1SubmissionBoundary(t *testing.T) {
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
		sendJSON(t, w, `{"id":"opted_in","state":"running","sequence":1}`)
	})
	_, err := h.run(bounded(t), "run", "--provider", "anthropic", "--auth", "api-key",
		"--model", "chosen", "--prompt", "task", "--session", "prior", "--detach",
		"--cache", "provider-default", "--context-bytes", "500000",
		"--compact-at-tokens", "9000", "--compact", "--compaction-max-tokens", "1000",
		"--context-window-tokens", "12000", "--context-margin-tokens", "300",
		"--max-tokens", "4096",
		"--retries", "2", "--model-limits", "--max-tasks", "3", "--task-turns", "8",
		"--memory", "workspace", "--allow-memory-write", "--allow-write=false", "--allow-exec=false")
	if err != nil {
		t.Fatal(err)
	}
	request := <-received
	want := map[string]string{
		"cache": `"provider-default"`, "context_bytes": "500000", "compact_at_tokens": "9000",
		"compact": "true", "compaction_max_tokens": "1000", "context_window_tokens": "12000",
		"context_margin_tokens": "300", "max_retries": "2", "model_limits": "true",
		"max_tasks": "3", "task_turns": "8", "memory_scope": `"workspace"`, "allow_memory_write": "true",
		"allow_write": "false", "allow_exec": "false",
	}
	for key, value := range want {
		if string(request[key]) != value {
			t.Errorf("%s = %s, want %s", key, request[key], value)
		}
	}
}

func TestPlanCanReadMemoryDelegateAndResolveItsModelWindow(t *testing.T) {
	received := make(chan map[string]json.RawMessage, 1)
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		var request map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		received <- request
		w.WriteHeader(http.StatusAccepted)
		sendJSON(t, w, `{"id":"recce_options","state":"running","sequence":1}`)
	})
	_, err := h.run(bounded(t), "plan", "--provider", "anthropic", "--auth", "oauth",
		"--model", "chosen", "--prompt", "task", "--detach", "--model-limits",
		"--context-margin-tokens", "100", "--max-tasks", "1", "--task-turns", "2", "--memory", "all")
	if err != nil {
		t.Fatal(err)
	}
	request := <-received
	var values = map[string]string{}
	for _, key := range []string{"mode", "model_limits", "context_margin_tokens", "max_tasks", "task_turns", "memory_scope", "allow_write", "allow_exec", "investigation"} {
		values[key] = string(request[key])
	}
	want := map[string]string{"mode": `"plan"`, "model_limits": "true", "context_margin_tokens": "100",
		"max_tasks": "1", "task_turns": "2", "memory_scope": `"all"`, "allow_write": "false", "allow_exec": "true", "investigation": "true"}
	if !reflect.DeepEqual(values, want) {
		t.Errorf("read-only options changed: got %v, want %v", values, want)
	}
	for _, key := range []string{"context_window_tokens", "allow_memory_write"} {
		if _, exists := request[key]; exists {
			t.Errorf("omitted %s was silently enabled", key)
		}
	}
}
