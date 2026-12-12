package cli_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/protocol"
)

type extractCore struct {
	mu      sync.Mutex
	final   string
	runs    []map[string]any
	prompts []string
}

func newExtractCore() *extractCore {
	return &extractCore{final: "completed", runs: []map[string]any{
		{"id": "R1", "state": "completed", "sequence": 1, "session_id": "S1", "session_index": 1, "created_at": "2026-11-18T09:00:00Z",
			"request": map[string]any{"request_id": "q1", "workspace": "/work", "mode": "work", "provider": "openai", "auth": "oauth",
				"model": "gpt", "prompt": "task"}},
	}}
}

func (e *extractCore) find(id string) map[string]any {
	for _, run := range e.runs {
		if run["id"] == id {
			return run
		}
	}
	return nil
}

func (e *extractCore) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		defer e.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		encode := func(value any) { _ = json.NewEncoder(w).Encode(value) }
		switch {
		case r.URL.Path == "/v1/memory/controls":
			encode(map[string]any{"workspace": r.URL.Query().Get("workspace"), "session_id": r.URL.Query().Get("session_id"),
				"mode": "on", "memory_scope": "all", "revision": 1, "observed": "recorded", "time": "2026-11-24T06:00:00Z"})
		case r.URL.Path == "/v1/memory/sources/eligibility":
			var q struct {
				Workspace string `json:"workspace"`
				Session   string `json:"session_id"`
				Sources   []struct {
					RunID    string `json:"run_id"`
					Sequence uint64 `json:"sequence"`
				} `json:"sources"`
			}
			_ = json.Unmarshal(body, &q)
			rows := make([]map[string]any, len(q.Sources))
			for i, s := range q.Sources {
				rows[i] = map[string]any{"run_id": s.RunID, "sequence": s.Sequence, "status": "eligible"}
			}
			encode(map[string]any{"workspace": q.Workspace, "session_id": q.Session, "mode": "on", "control_revision": 1, "sources": rows})
		case r.URL.Path == "/v1/models/slots":
			encode(map[string]any{"slots": []map[string]any{{"name": "plan",
				"primary": map[string]any{"provider": "openai", "auth": "oauth", "model": "gpt"}}}})
		case r.URL.Path == "/v1/memory":
			encode(map[string]any{"revision": 0, "entries": []any{}})
		case r.URL.Path == "/v1/runs" && r.Method == http.MethodGet:
			encode(e.runs)
		case r.URL.Path == "/v1/runs" && r.Method == http.MethodPost:
			var request protocol.Request
			_ = json.Unmarshal(body, &request)
			e.prompts = append(e.prompts, request.Prompt)
			run := map[string]any{"id": "X1", "state": e.final, "sequence": 1, "session_id": "X1", "session_index": 1,
				"created_at": "2026-11-18T10:00:00Z", "request": json.RawMessage(body)}
			e.runs = append(e.runs, run)
			w.WriteHeader(http.StatusAccepted)
			encode(run)
		case r.URL.Path == "/v1/runs/R1/events":
			if r.URL.Query().Get("after") == "0" {
				encode(map[string]any{"sequence": 1, "run_id": "R1", "kind": "message", "owner": map[string]any{},
					"message": map[string]any{"role": "user", "content": "drafts 파일은 지우지 마"}})
			}
		case r.URL.Path == "/v1/runs/X1/events":
			encode(map[string]any{"sequence": 1, "run_id": "X1", "kind": "message",
				"message": map[string]any{"role": "assistant", "content": `{"version":2,"changes":[]}`}})
		case strings.HasPrefix(r.URL.Path, "/v1/runs/"):
			encode(e.find(strings.TrimPrefix(r.URL.Path, "/v1/runs/")))
		case r.URL.Path == "/v1/memory/proposals":
			if !strings.Contains(string(body), `"run_id":"X1"`) {
				t.Errorf("decided another run: %s", body)
			}
			sendJSON(t, w, `{"run_id":"X1","items":[{"index":0,"op":"add","key":{"scope":"user","id":"boundary-draft-files"},"status":"held"},`+
				`{"index":1,"op":"add","status":"rejected","reason":"secret_in_quote","rule":"C5","detail":"point at a span without the secret value"}]}`)
		default:
			http.NotFound(w, r)
		}
	}
}

func TestMemoryExtractPrintsDecisionsAndExitCodes(t *testing.T) {
	core := newExtractCore()
	h := newFeatureHarness(t, core.handler(t))
	output, err := h.run(bounded(t), "memory", "extract", "--workspace", "/work")
	if err != nil {
		t.Fatal(err)
	}
	want := "memory: no change\nheld boundary-draft-files\nrejected add: secret_in_quote (C5) point at a span without the secret value\n"
	if string(output) != want || len(core.prompts) != 1 || !strings.HasPrefix(core.prompts[0], "Biv memory extraction v1 session=S1 from=start through=R1:1\n") {
		t.Fatalf("text output %q, prompts %q", output, core.prompts)
	}

	core = newExtractCore()
	h = newFeatureHarness(t, core.handler(t))
	output, err = h.run(bounded(t), "memory", "extract", "--session", "S1", "--workspace", "/work", "--output", "json")
	var result struct {
		SessionID string `json:"session_id"`
		RunID     string `json:"run_id"`
		Through   struct {
			RunID    string `json:"run_id"`
			Sequence uint64 `json:"sequence"`
		} `json:"through"`
		Decision struct {
			Items []protocol.MemoryDecisionItem `json:"items"`
		} `json:"decision"`
		Memory protocol.MemoryChangeCounts `json:"memory"`
	}
	if err != nil || json.Unmarshal(output, &result) != nil || result.SessionID != "S1" || result.RunID != "X1" ||
		result.Through.RunID != "R1" || result.Through.Sequence != 1 || len(result.Decision.Items) != 2 ||
		result.Decision.Items[1].Rule != "C5" || result.Memory != (protocol.MemoryChangeCounts{}) {
		t.Fatalf("json output %s: %v", output, err)
	}

	for _, tc := range []struct {
		name string
		edit func(*extractCore)
		args []string
		code int
	}{
		{"run failed", func(e *extractCore) { e.final = "failed" }, nil, cli.ExitRunEnded},
		{"bad output", func(*extractCore) {}, []string{"--output", "stream-json"}, cli.ExitUsage},
		{"unknown session", func(*extractCore) {}, []string{"--session", "S9"}, cli.ExitUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := newExtractCore()
			tc.edit(core)
			h := newFeatureHarness(t, core.handler(t))
			_, err := h.run(bounded(t), append([]string{"memory", "extract", "--workspace", "/work"}, tc.args...)...)
			if code := cli.ExitCode(err); code != tc.code {
				t.Fatalf("exit %d, want %d: %v", code, tc.code, err)
			}
		})
	}
}

func TestMemoryModeUsesObservedRevisionWithoutWideningScope(t *testing.T) {
	var changes []protocol.MemoryControlChange
	lookups := 0
	currentMode := "on"
	currentRevision := uint64(3)
	h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/memory/controls":
			if r.Method == http.MethodGet {
				lookups++
				if r.URL.Query().Get("workspace") != "/work" || r.URL.Query().Get("session_id") != "S1" {
					t.Errorf("wrong control lookup: %s", r.URL)
				}
				json.NewEncoder(w).Encode(map[string]any{"workspace": "/work", "session_id": "S1", "mode": currentMode,
					"memory_scope": "workspace", "revision": currentRevision, "observed": "recorded", "time": "2026-11-24T06:00:00Z"})
				return
			}
			var change protocol.MemoryControlChange
			if err := json.NewDecoder(r.Body).Decode(&change); err != nil {
				t.Fatal(err)
			}
			changes = append(changes, change)
			if len(changes) == 1 {
				currentMode = string(change.Mode)
				currentRevision = 5
			}
			json.NewEncoder(w).Encode(map[string]any{"workspace": "/work", "session_id": "S1", "mode": change.Mode,
				"memory_scope": "workspace", "revision": 5, "observed": "recorded", "time": "2026-11-24T06:01:00Z",
				"request_id": change.RequestID, "expected_revision": change.ExpectedRevision})
		default:
			t.Errorf("unexpected request: %s", r.URL)
			http.NotFound(w, r)
		}
	})
	output, err := h.run(bounded(t), "memory", "mode", "--workspace", "/work", "--session", "S1", "off")
	if err != nil || len(changes) != 1 || changes[0].ExpectedRevision != 3 || changes[0].Mode != protocol.MemoryModeOff ||
		!strings.Contains(string(output), "Memory off") || !strings.Contains(string(output), "Existing records are kept") {
		t.Fatalf("mode change: %s %+v %v", output, changes, err)
	}
	output, err = h.run(bounded(t), "memory", "mode", "--workspace", "/work", "--session", "S1")
	if err != nil || len(changes) != 1 || !strings.Contains(string(output), "Memory off") {
		t.Fatalf("read changed policy: %s %+v %v", output, changes, err)
	}
	currentMode, currentRevision = "on", 8
	output, err = h.run(bounded(t), "memory", "mode", "--workspace", "/work", "--session", "S1",
		"--request-id", changes[0].RequestID, "--expected-revision", "3", "off")
	if err != nil || len(changes) != 2 || changes[1] != changes[0] || lookups != 4 ||
		!strings.Contains(string(output), "Recorded memory change: off") || !strings.Contains(string(output), "Memory on") {
		t.Fatalf("receipt retry changed its identity: %s %+v lookups=%d %v", output, changes, lookups, err)
	}
}
