package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

type memoryCore struct {
	t          *testing.T
	mu         sync.Mutex
	runs       []map[string]any
	events     map[string][]map[string]any
	submitted  []protocol.Request
	bodies     []string
	decided    []string
	baselines  []string
	decide     func(runID string) (int, string)
	extraction string
	handle     func(w http.ResponseWriter, r *http.Request, body []byte) bool
	live       string
}

const memoryWorkspace = "/work"

func TestMemoryControlsFilterBeforeRecallAndSubmission(t *testing.T) {
	for _, mode := range []string{"off", "recall-only", "on", "all-excluded", "refused", "wrong-source", "wrong-manifest", "lookup-error", "control-changed"} {
		t.Run(mode, func(t *testing.T) {
			core, c := newMemoryCore(t)
			observed := mode
			if mode != "off" && mode != "recall-only" {
				observed = "on"
			}
			reads, checks := 0, 0
			core.handle = func(w http.ResponseWriter, r *http.Request, body []byte) bool {
				switch r.URL.Path {
				case "/v1/memory/controls":
					if mode == "lookup-error" {
						http.Error(w, "unavailable", http.StatusServiceUnavailable)
						return true
					}
					if r.Method != "GET" || r.URL.Query().Get("workspace") != "/work" || r.URL.Query().Get("session_id") != "S1" {
						t.Errorf("control lookup: %s %s", r.Method, r.URL)
					}
					fmt.Fprintf(w, `{"workspace":"/work","session_id":"S1","mode":%q,"revision":9,"time":"2026-11-24T06:00:00Z","memory_scope":"workspace","observed":"recorded"}`, observed)
				case "/v1/memory/sources/eligibility":
					var refs struct {
						Workspace string           `json:"workspace"`
						Session   string           `json:"session_id"`
						Sources   []MemoryPosition `json:"sources"`
					}
					if r.Method != "POST" || json.Unmarshal(body, &refs) != nil || refs.Workspace != "/work" || refs.Session != "S1" ||
						!slices.Equal(refs.Sources, []MemoryPosition{{"R1", 1}, {"R1", 2}, {"R1", 4}}) || strings.Contains(string(body), "drafts") {
						t.Errorf("metadata preflight: %s %s", r.Method, body)
					}
					checks++
					rows := `[{"run_id":"R1","sequence":1,"status":"excluded","reason":"control_disabled"},{"run_id":"R1","sequence":2,"status":"unknown","reason":"unknown_origin"},{"run_id":"R1","sequence":4,"status":"eligible"}]`
					if mode == "all-excluded" {
						rows = strings.Replace(rows, `"eligible"`, `"excluded","reason":"control_disabled"`, 1)
					}
					if mode == "wrong-source" {
						rows = strings.Replace(rows, `"sequence":4`, `"sequence":5`, 1)
					}
					revision := 9
					if mode == "control-changed" {
						revision++
					}
					fmt.Fprintf(w, `{"workspace":"/work","session_id":"S1","mode":"on","control_revision":%d,"sources":%s}`, revision, rows)
				case "/v1/memory":
					reads++
					if checks == 0 || r.URL.Query().Get("scope") != "workspace" {
						t.Error("records read before preflight or outside ceiling")
					}
					fmt.Fprint(w, `{"revision":0,"entries":[]}`)
				case "/v1/runs":
					if r.Method == "POST" && mode == "wrong-manifest" {
						var req protocol.Request
						if json.Unmarshal(body, &req) != nil || req.MemoryExtraction == nil {
							t.Error("missing marked request")
							return true
						}
						req.MemoryExtraction.Sources[0].Sequence = 3
						json.NewEncoder(w).Encode(map[string]any{"id": "X", "session_id": "X", "state": "running", "request": req})
						return true
					}
					if r.Method == "POST" && mode == "refused" {
						w.WriteHeader(409)
						fmt.Fprint(w, `{"error":"source changed","code":"memory_source_ineligible"}`)
						return true
					}
					return false
				default:
					return false
				}
				return true
			}
			got, err := c.ExtractMemory(t.Context(), "/work", "S1")
			switch mode {
			case "refused", "wrong-source", "lookup-error", "wrong-manifest":
				if err == nil || len(core.decided) != 0 || got.Through != got.From {
					t.Fatalf("unconfirmed extraction: %+v, %v", got, err)
				}
				if mode == "refused" {
					var e *HTTPError
					if !errors.As(err, &e) || e.Status != 409 || e.Code != "memory_source_ineligible" {
						t.Fatalf("lost admission refusal: %v", err)
					}
				}
			case "on":
				if err != nil || len(core.bodies) != 1 || got.Events != 1 || got.Through.Sequence != 5 {
					t.Fatalf("selected span: %+v, %v", got, err)
				}
				if got.Mode != "on" || got.Excluded != 1 || got.Unknown != 1 || got.Skipped != "" {
					t.Fatalf("lost observed selection: %+v", got)
				}
				var manifest struct {
					Extraction struct {
						Session string           `json:"session_id"`
						Sources []MemoryPosition `json:"sources"`
					} `json:"memory_extraction"`
				}
				if json.Unmarshal([]byte(core.bodies[0]), &manifest) != nil || manifest.Extraction.Session != "S1" || !slices.Equal(manifest.Extraction.Sources, []MemoryPosition{{"R1", 4}}) ||
					strings.Contains(core.submitted[0].Prompt, "drafts") || strings.Contains(core.submitted[0].Prompt, "알겠습니다") || !strings.Contains(core.submitted[0].Prompt, "배포는") {
					t.Fatal("prompt and typed manifest must contain only the eligible source")
				}
			default:
				if err != nil || reads != 0 || len(core.bodies) != 0 || len(core.decided) != 0 || got.Through != got.From {
					t.Fatalf("disabled/excluded extraction: records=%d runs=%d through=%v: %v", reads, len(core.bodies), got.Through, err)
				}
				skip := "learning_disabled"
				if mode == "all-excluded" {
					skip = "no_eligible_sources"
				} else if mode == "control-changed" {
					skip = "control_changed"
				}
				if got.Mode != protocol.MemoryMode(observed) || got.Skipped != skip {
					t.Fatalf("wrong skip outcome: %+v", got)
				}
			}
		})
	}
}

func newMemoryCore(t *testing.T) (*memoryCore, *Client) {
	t.Helper()
	core := &memoryCore{t: t,
		events: map[string][]map[string]any{}, extraction: "completed"}
	core.addRun("R1", "S1", 1, "completed", []map[string]any{
		{"kind": "message", "message": map[string]any{"role": "user", "content": "drafts 파일은 지우지 마\n그리고 테스트"},
			"owner": map[string]any{"pasted": []map[string]int{{"start": 0, "end": 2}}}},
		{"kind": "message", "message": map[string]any{"role": "assistant", "content": "알겠습니다."}},
		{"kind": "message", "message": map[string]any{"role": "tool", "content": "secret tool output", "tool_call_id": "c1"}},
		{"kind": "instruction_queued", "instruction": map[string]any{"request_id": "i1", "text": "배포는 다음 주까지 멈춰"}, "owner": map[string]any{}},
		{"kind": "instruction_applied", "instruction": map[string]any{"request_id": "i1", "text": "배포는 다음 주까지 멈춰"},
			"message": map[string]any{"role": "user", "content": "배포는 다음 주까지 멈춰"}, "owner": map[string]any{}},
	})
	server := httptest.NewServer(http.HandlerFunc(core.serve))
	t.Cleanup(server.Close)
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
	}}
	t.Cleanup(transport.CloseIdleConnections)
	return core, &Client{http: &http.Client{Transport: transport}}
}

func TestMemoryControlReceiptBindsChangeAndPreservesObservation(t *testing.T) {
	core, c := newMemoryCore(t)
	change := protocol.MemoryControlChange{RequestID: "change-1", Workspace: "/work", SessionID: "S1", Mode: protocol.MemoryModeOff, ExpectedRevision: 2}
	base := `{"request_id":"change-1","expected_revision":2,"workspace":"/work","session_id":"S1","mode":"off","memory_scope":"all","revision":9,"time":"2026-11-24T06:00:00Z","observed":"recorded","future":{"kept":1}}`
	response := base
	core.handle = func(w http.ResponseWriter, r *http.Request, body []byte) bool {
		if r.URL.Path != "/v1/memory/controls" {
			return false
		}
		if r.Method == "POST" {
			var req map[string]json.RawMessage
			if json.Unmarshal(body, &req) != nil || len(req) != 5 || string(req["expected_revision"]) != strconv.FormatUint(change.ExpectedRevision, 10) || string(req["mode"]) != `"off"` || string(req["workspace"]) != `"/work"` || string(req["session_id"]) != `"S1"` || string(req["request_id"]) != `"change-1"` {
				t.Errorf("bad CAS body %s", body)
			}
		}
		fmt.Fprint(w, response)
		return true
	}
	got, err := c.ChangeMemoryControls(t.Context(), change)
	wire, _ := json.Marshal(got)
	if err != nil || got.Revision != 9 || got.MemoryScope != "all" || !strings.Contains(string(wire), `"future":{"kept":1}`) {
		t.Fatalf("lost receipt: %s %v", wire, err)
	}
	for _, pair := range [][2]string{{`"S1"`, `"S2"`}, {`"/work"`, `"/else"`}, {`"change-1"`, `"change-2"`}, {`"off"`, `"on"`}, {`"all"`, `"other"`}, {`"expected_revision":2`, `"expected_revision":1`}, {`"revision":9`, `"revision":2`}, {`"time":"2026-11-24T06:00:00Z",`, ``}} {
		response = strings.Replace(base, pair[0], pair[1], 1)
		if _, err := c.ChangeMemoryControls(t.Context(), change); !errors.Is(err, protocol.ErrProtocol) {
			t.Errorf("accepted receipt with %s -> %s: %v", pair[0], pair[1], err)
		}
	}
	change.ExpectedRevision = 0
	response = strings.Replace(base, `"expected_revision":2,`, "", 1)
	if _, err := c.ChangeMemoryControls(t.Context(), change); !errors.Is(err, protocol.ErrProtocol) {
		t.Fatalf("accepted omitted CAS zero: %v", err)
	}
	response = `{"workspace":"/work","session_id":"S1","mode":"on","memory_scope":"","revision":0,"observed":"default"}`
	observation, err := c.MemoryControls(t.Context(), "/work", "S1")
	if err != nil || observation.Observed != "default" || observation.Time != nil || observation.MemoryScope != "" {
		t.Fatalf("default observation: %+v, %v", observation, err)
	}
	response = strings.Replace(response, `"revision":0,`, "", 1)
	if _, err := c.MemoryControls(t.Context(), "/work", "S1"); !errors.Is(err, protocol.ErrProtocol) {
		t.Fatalf("accepted missing revision: %v", err)
	}
}

func TestMemoryControlsHistorySpansMultipleSourceBatches(t *testing.T) {
	for _, eligible := range []bool{false, true} {
		t.Run(fmt.Sprint("all-eligible-", eligible), func(t *testing.T) {
			core, c := newMemoryCore(t)
			var events []map[string]any
			for range 2051 {
				events = append(events, map[string]any{"kind": "message", "message": map[string]any{"role": "user", "content": "x"}})
			}
			core.addRun("R2", "S1", 2, "completed", events)
			n, checks := 0, 0
			core.handle = func(w http.ResponseWriter, r *http.Request, body []byte) bool {
				switch r.URL.Path {
				case "/v1/memory/controls":
					fmt.Fprint(w, `{"workspace":"/work","session_id":"S1","mode":"on","memory_scope":"","revision":0,"observed":"default"}`)
				case "/v1/memory/sources/eligibility":
					var q protocol.MemoryEligibilityRequest
					if json.Unmarshal(body, &q) != nil || q.SessionID != "S1" || len(q.Sources) > 2048 {
						t.Errorf("invalid preflight batch")
					}
					res := protocol.MemoryEligibility{SessionID: "S1", Workspace: "/work", Mode: "on"}
					for _, ref := range q.Sources {
						row := protocol.MemorySourceStatus{MemorySourceRef: ref, Status: "eligible"}
						if !eligible && (ref.RunID != "R2" || ref.Sequence != 2051) {
							row.Status, row.Reason = "unknown", "unknown_origin"
						}
						res.Sources = append(res.Sources, row)
					}
					n += len(q.Sources)
					checks++
					json.NewEncoder(w).Encode(res)
				case "/v1/memory":
					t.Error("read records with empty scope")
				default:
					return false
				}
				return true
			}
			got, err := c.ExtractMemory(t.Context(), "/work", "S1")
			if err != nil || checks < 2 || n != 2054 || got.Through != (MemoryPosition{"R2", 2051}) {
				t.Fatalf("partial catch-up n=%d checks=%d: %+v %v", n, checks, got, err)
			}
			var submitted []protocol.MemorySourceRef
			for _, req := range core.submitted {
				if req.MemoryExtraction == nil || len(req.MemoryExtraction.Sources) > 2048 {
					t.Fatal("unmarked or oversized model request")
				}
				submitted = append(submitted, req.MemoryExtraction.Sources...)
			}
			var want []protocol.MemorySourceRef
			if eligible {
				want = append(want, protocol.MemorySourceRef{RunID: "R1", Sequence: 1}, protocol.MemorySourceRef{RunID: "R1", Sequence: 2}, protocol.MemorySourceRef{RunID: "R1", Sequence: 4})
				for i := range 2051 {
					want = append(want, protocol.MemorySourceRef{RunID: "R2", Sequence: uint64(i + 1)})
				}
			} else {
				want = []protocol.MemorySourceRef{{RunID: "R2", Sequence: 2051}}
			}
			if !slices.Equal(submitted, want) || got.Events != len(want) || got.Unknown != 2054-len(want) {
				t.Fatalf("history lost or widened: %d submitted, %d eligible, %d unknown", len(submitted), got.Events, got.Unknown)
			}
			again, err := c.ExtractMemory(t.Context(), "/work", "S1")
			if err != nil || again.From != got.Through || again.Events != 0 || again.Memory != (protocol.MemoryChangeCounts{}) {
				t.Fatalf("decision replay recounted: %+v %v", again, err)
			}
		})
	}
}

func TestInitialMemoryModeKeepsItsBoundAdmission(t *testing.T) {
	core, c := newMemoryCore(t)
	req := protocol.Request{Workspace: "/work", RequestID: "start-policy", Mode: "work", ModelSlot: "plan", Prompt: "hi", MemoryMode: "off", MemoryScope: "all"}
	if _, err := c.SubmitMemoryMode(t.Context(), req); err != nil || len(core.submitted) != 1 || core.submitted[0].MemoryScope != "all" || core.submitted[0].MemoryMode != "off" {
		t.Fatalf("initial mode or ceiling lost: %v", err)
	}
	core.handle = func(w http.ResponseWriter, r *http.Request, body []byte) bool {
		if r.URL.Path != "/v1/runs" || r.Method != "POST" {
			return false
		}
		var admitted protocol.Request
		json.Unmarshal(body, &admitted)
		admitted.MemoryMode = ""
		json.NewEncoder(w).Encode(map[string]any{"id": "X", "session_id": "X", "state": "running", "request": admitted})
		return true
	}
	if _, err := c.SubmitMemoryMode(t.Context(), req); !errors.Is(err, protocol.ErrProtocol) {
		t.Fatalf("receipt dropped initial mode: %v", err)
	}
	req.SessionID = "S1"
	if _, err := c.SubmitMemoryMode(t.Context(), req); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("continuation override: %v", err)
	}
	for _, work := range []bool{false, true} {
		t.Run(fmt.Sprint("shared-submit-work-", work), func(t *testing.T) {
			core, c := newMemoryCore(t)
			req.SessionID = ""
			submit := c.Submit
			if work {
				submit = c.SubmitWork
			}
			if _, err := submit(t.Context(), req); err != nil || len(core.submitted) != 1 || core.submitted[0].MemoryMode != protocol.MemoryModeOff {
				t.Fatalf("shared boundary lost the explicit mode: %v", err)
			}
		})
	}
}

func (m *memoryCore) addRun(id, session string, index int, state string, events []map[string]any) {
	m.runs = append(m.runs, map[string]any{"id": id, "state": state, "sequence": len(events), "session_id": session,
		"session_index": index, "created_at": fmt.Sprintf("2026-11-18T09:%02d:00Z", len(m.runs)),
		"request": map[string]any{"request_id": "q-" + id, "workspace": memoryWorkspace, "mode": "work",
			"provider": "openai", "auth": "oauth", "model": "gpt", "prompt": "task", "max_turns": 0}})
	for i, event := range events {
		event["sequence"], event["run_id"] = uint64(i+1), id
	}
	m.events[id] = events
}

func (m *memoryCore) run(id string) map[string]any {
	for _, run := range m.runs {
		if run["id"] == id {
			return run
		}
	}
	return nil
}

func (m *memoryCore) serve(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	if m.handle != nil && m.handle(w, r, body) {
		return
	}
	encode := func(value any) { _ = json.NewEncoder(w).Encode(value) }
	switch {
	case r.URL.Path == "/v1/memory/controls" && r.Method == http.MethodGet:
		encode(map[string]any{"workspace": r.URL.Query().Get("workspace"), "session_id": r.URL.Query().Get("session_id"),
			"mode": "on", "memory_scope": "all", "revision": 1, "observed": "recorded", "time": "2026-11-24T06:00:00Z"})
	case r.URL.Path == "/v1/memory/sources/eligibility":
		var q struct {
			Workspace string           `json:"workspace"`
			Session   string           `json:"session_id"`
			Sources   []MemoryPosition `json:"sources"`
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
	case r.URL.Path == "/v1/memory" && r.Method == http.MethodGet:
		if r.URL.Query().Get("scope") != "all" || r.URL.Query().Get("workspace") != memoryWorkspace {
			m.t.Errorf("memory read widened: %s", r.URL)
		}
		encode(map[string]any{"revision": 0, "entries": []any{}})
	case r.URL.Path == "/v1/runs" && r.Method == http.MethodGet:
		encode(m.runs)
	case r.URL.Path == "/v1/runs" && r.Method == http.MethodPost:
		var request protocol.Request
		if err := json.Unmarshal(body, &request); err != nil {
			m.t.Fatal(err)
		}
		m.submitted, m.bodies = append(m.submitted, request), append(m.bodies, string(body))
		id := "X" + strconv.Itoa(len(m.submitted))
		reply := protocol.MemoryExtractionProposal{Version: 2, Changes: []protocol.MemoryExtractionChange{}}.String()
		recorded := json.RawMessage(body)
		if request.ModelSlot != "" && request.Model == "" {
			resolved := request
			resolved.Provider, resolved.Auth, resolved.Model = "openai", "oauth", "gpt"
			resolved.Reasoning, resolved.AllowRouteChange = protocol.Reasoning{Effort: "high"}, true
			resolved.ModelChoice = &protocol.ModelChoice{Slot: request.ModelSlot, Candidate: "primary", Reason: "primary"}
			raw, err := json.Marshal(resolved)
			if err != nil {
				m.t.Fatal(err)
			}
			recorded = raw
		}
		m.runs = append(m.runs, map[string]any{"id": id, "state": "running", "sequence": 1, "session_id": id, "session_index": 1,
			"created_at": fmt.Sprintf("2026-11-18T10:%02d:00Z", len(m.submitted)), "request": recorded})
		m.events[id] = []map[string]any{{"sequence": uint64(1), "run_id": id, "kind": "message",
			"message": map[string]any{"role": "assistant", "content": reply}}}
		w.WriteHeader(http.StatusAccepted)
		encode(m.run(id))
	case strings.HasSuffix(r.URL.Path, "/events"):
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/runs/"), "/events")
		after, _ := strconv.ParseUint(r.URL.Query().Get("after"), 10, 64)
		for _, event := range m.events[id] {
			if event["sequence"].(uint64) > after {
				encode(event)
			}
		}
		run := m.run(id)
		if id == m.live && run["state"] == "running" {
			w.(http.Flusher).Flush()
			m.mu.Unlock()
			<-r.Context().Done()
			m.mu.Lock()
			return
		}
		if run["state"] == "running" {
			run["state"] = m.extraction
		}
	case strings.HasPrefix(r.URL.Path, "/v1/runs/"):
		encode(m.run(strings.TrimPrefix(r.URL.Path, "/v1/runs/")))
	case r.URL.Path == "/v1/memory/proposals":
		var request protocol.MemoryDecisionRequest
		_ = json.Unmarshal(body, &request)
		var wire map[string]any
		_ = json.Unmarshal(body, &wire)
		baseline, _ := wire["identity_baseline"].(string)
		m.baselines = append(m.baselines, baseline)
		if run := m.run(request.RunID); run == nil || run["state"] != "completed" {
			m.t.Errorf("proposals posted for %s before its run completed", request.RunID)
		}
		m.decided = append(m.decided, request.RunID)
		status, response := http.StatusOK, ""
		if m.decide != nil {
			if status, response = m.decide(request.RunID); status == 0 {
				status = http.StatusOK
			}
		}
		if response == "" {
			response = `{"run_id":"` + request.RunID + `","future":true,"items":[` +
				`{"index":0,"op":"add","key":{"scope":"user","id":"boundary-draft-files"},"status":"adopted","entry":` + typedEntry + `},` +
				`{"index":1,"op":"add","status":"rejected","reason":"secret_in_quote","rule":"C5","detail":"point at a span without the secret value"}]}`
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	default:
		http.NotFound(w, r)
	}
}

const typedEntry = `{"scope":"user","id":"boundary-draft-files","revision":41,"content":"drafts 파일은 지우지 마","retracted":false,` +
	`"origin":{"kind":"memory_policy","run_id":"X1"},"updated_at":"2026-11-18T10:00:00Z","metadata":{"v":1,"type":"boundary",` +
	`"uid":"m-7f3k9q2xw4hd8c5tna6b","kind":"explicit","state":"active","reason":"The user forbade deleting draft files",` +
	`"sources":[{"workspace":"/work","run_id":"R1","sequence":1,"sha256":"` + digest64 + `","quote":"drafts 파일은 지우지 마",` +
	`"start":0,"end":17,"speaker":"owner"}]}}`

const digest64 = "9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e9c1e"

func TestExtractMemoryRunsOnTheLightSlotWhenTheEngineSetsOne(t *testing.T) {
	core, c := newMemoryCore(t)
	core.handle = func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.URL.Path != "/v1/models/slots" {
			return false
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"slots": []map[string]any{
			{"name": "plan", "primary": map[string]any{"provider": "openai", "auth": "oauth", "model": "gpt"}},
			{"name": "light", "primary": map[string]any{"provider": "openai", "auth": "oauth", "model": "luna"}}}})
		return true
	}
	if _, err := c.ExtractMemory(t.Context(), memoryWorkspace, "S1"); err != nil {
		t.Fatal(err)
	}
	if len(core.submitted) != 1 || core.submitted[0].ModelSlot != "light" {
		t.Fatalf("extraction ran on %+v", core.submitted)
	}
}

func TestExtractMemoryMarksEventsDecidesAfterTheRunAndAdvances(t *testing.T) {
	core, c := newMemoryCore(t)
	result, err := c.ExtractMemory(t.Context(), memoryWorkspace, "S1")
	if err != nil {
		t.Fatal(err)
	}
	if len(core.submitted) != 1 || len(core.decided) != 1 || core.decided[0] != "X1" || result.RunID != "X1" {
		t.Fatalf("extraction submitted %d runs and decided %v: %+v", len(core.submitted), core.decided, result)
	}
	r := core.submitted[0]
	if !protocol.MemoryExtractionRequestID(r.RequestID) || r.Mode != "plan" || r.MaxTurns != 1 || r.ModelSlot != "plan" ||
		r.SessionID != "" || r.MemoryScope != "" || r.AllowWrite || r.AllowExec || r.AllowMemoryWrite || r.Research ||
		r.Browser != nil || len(r.Skills) != 0 || r.Instructions != protocol.MemoryExtractionInstructions() {
		t.Fatalf("extraction run is not a tool-less one-turn plan on the plan slot: %+v", r)
	}
	if !strings.Contains(r.Prompt, "\n"+protocol.IdentityDraft+"\n") || !slices.Equal(core.baselines, []string{protocol.IdentityDraft}) {
		t.Fatalf("the extraction did not show the built-in identity or send it as baseline: %q", core.baselines)
	}
	for _, want := range []string{
		"Biv memory extraction v1 session=S1 from=start through=R1:5\n",
		`<event run_id="R1" sequence="1" role="user" speaker="owner" chars="0-24" pasted="0-2">` + "\n@0|drafts 파일은 지우지 마\n@17|그리고 테스트\n</event>",
		`<event run_id="R1" sequence="2" role="assistant" speaker="agent" chars="0-6">`,
		`<event run_id="R1" sequence="4" role="instruction" speaker="owner" chars="0-13">` + "\n@0|배포는 다음 주까지 멈춰\n",
	} {
		if !strings.Contains(r.Prompt, want) {
			t.Errorf("extraction prompt lacks %q:\n%s", want, r.Prompt)
		}
	}
	if strings.Contains(r.Prompt, `sequence="3"`) || strings.Contains(r.Prompt, `sequence="5"`) || strings.Contains(r.Prompt, "secret tool output") {
		t.Fatalf("tool output or a repeated interjection entered the prompt:\n%s", r.Prompt)
	}
	if result.From != (MemoryPosition{}) || result.Through != (MemoryPosition{RunID: "R1", Sequence: 5}) || result.Events != 3 ||
		result.Memory != (protocol.MemoryChangeCounts{Added: 1}) || result.Memory.Line() != "memory +1" {
		t.Fatalf("extraction result: %+v", result)
	}
	rejected := result.Decision.Items[1]
	if rejected.Status != protocol.MemoryRejected || rejected.Reason != "secret_in_quote" || rejected.Rule != "C5" ||
		result.Decision.Items[0].Entry.Metadata.Type != "boundary" {
		t.Fatalf("decision items lost their status or rule: %+v", result.Decision.Items)
	}
	raw, _ := json.Marshal(result.Decision)
	if !strings.Contains(string(raw), `"future":true`) {
		t.Fatal("the original decision response was not preserved")
	}

	again, err := c.ExtractMemory(t.Context(), memoryWorkspace, "S1")
	if err != nil || again.RunID != "" || len(core.submitted) != 1 || again.From != result.Through {
		t.Fatalf("a covered span was extracted again: %+v (%d runs): %v", again, len(core.submitted), err)
	}

	core.addRun("R2", "S1", 2, "completed", []map[string]any{
		{"kind": "message", "message": map[string]any{"role": "user", "content": "이어서"}, "owner": map[string]any{}}})
	next, err := c.ExtractMemory(t.Context(), memoryWorkspace, "S1")
	if err != nil || next.RunID != "X2" || !strings.HasPrefix(core.submitted[1].Prompt,
		"Biv memory extraction v1 session=S1 from=R1:5 through=R2:1\n") || strings.Contains(core.submitted[1].Prompt, "drafts") {
		t.Fatalf("the next extraction did not start where the last ended: %+v %v\n%s", next, err, core.submitted[1].Prompt)
	}
}

func (m *memoryCore) addRecordedRun(t *testing.T, id, state string, through int) {
	t.Helper()
	dir := "testdata"
	raw, err := os.ReadFile(filepath.Join(dir, "compaction-runs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var runs []struct {
		ID, State, Mode string
		Created         string `json:"created_at"`
		Session         string `json:"session_id"`
		Request         string `json:"request_id"`
	}
	if err := json.Unmarshal(raw, &runs); err != nil {
		t.Fatal(err)
	}
	index := map[string]int{}
	for _, r := range runs {
		index[r.Session]++
		if r.ID == id {
			r.State = state
		}
		m.runs = append(m.runs, map[string]any{"id": r.ID, "state": r.State, "session_id": r.Session,
			"session_index": index[r.Session], "created_at": r.Created, "request": map[string]any{"request_id": r.Request,
				"workspace": memoryWorkspace, "mode": r.Mode, "provider": "openai", "auth": "oauth", "model": "gpt", "prompt": "task"}})
		if r.ID == id {
			break
		}
	}
	file, err := os.Open(filepath.Join(dir, "compaction.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.UseNumber()
	var events []map[string]any
	for len(events) < through {
		var event map[string]any
		if err := decoder.Decode(&event); err != nil {
			t.Fatal(err)
		}
		event["sequence"] = uint64(len(events) + 1)
		events = append(events, event)
	}
	m.events[id] = events
}

func TestExtractMemoryThroughReadsTheRunningRunUpToTheNotice(t *testing.T) {
	core, c := newMemoryCore(t)
	core.runs, core.events = nil, map[string][]map[string]any{}
	core.addRecordedRun(t, "CR1", "running", 44)
	core.live = "CR1"
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	result, err := c.ExtractMemoryThrough(ctx, memoryWorkspace, "CR1", MemoryPosition{RunID: "CR1", Sequence: 27})
	if err != nil {
		t.Fatal(err)
	}
	if len(core.submitted) != 1 || result.RunID != "X1" || !slices.Equal(core.decided, []string{"X1"}) || result.Decision == nil ||
		result.From != (MemoryPosition{}) || result.Through != (MemoryPosition{RunID: "CR1", Sequence: 27}) || result.Events != 1 {
		t.Fatalf("bounded extraction %+v, decided %v", result, core.decided)
	}
	prompt := core.submitted[0].Prompt
	if !strings.HasPrefix(prompt, "Biv memory extraction v1 session=CR1 from=start through=CR1:27\n") ||
		!strings.Contains(prompt, `<event run_id="CR1" sequence="3" role="user" speaker="owner"`) ||
		strings.Contains(prompt, `sequence="33"`) {
		t.Fatalf("the bounded prompt did not stop at the notice:\n%s", prompt)
	}
	if core.run("CR1")["state"] != "running" {
		t.Fatal("the compacted run ended before the bounded extraction")
	}

	core.mu.Lock()
	x1 := core.run("X1")
	core.runs = nil
	core.addRecordedRun(t, "CR1", "completed", 57)
	core.runs = append(core.runs, x1)
	core.mu.Unlock()
	next, err := c.ExtractMemory(t.Context(), memoryWorkspace, "CR1")
	if err != nil || next.RunID != "X2" || next.From != result.Through || next.Through != (MemoryPosition{RunID: "CR1", Sequence: 57}) {
		t.Fatalf("the extraction after the run did not continue from the notice: %+v %v", next, err)
	}
	prompt = core.submitted[1].Prompt
	if !strings.HasPrefix(prompt, "Biv memory extraction v1 session=CR1 from=CR1:27 through=CR1:57\n") ||
		strings.Contains(prompt, `sequence="3"`) || !strings.Contains(prompt, `sequence="55" role="assistant"`) {
		t.Fatalf("a span was extracted twice or the rest was missed:\n%s", prompt)
	}
	gate := core.events["CR1"][32]["message"].(map[string]any)["content"].(string)
	if core.events["CR1"][32]["kind"] != "memory_gate" || next.Events != 1 || strings.Contains(prompt, gate[:60]) ||
		strings.Contains(prompt, `role="user"`) || strings.Contains(prompt, `speaker="owner"`) {
		t.Fatalf("the gate restatement entered the extraction (%d events):\n%s", next.Events, prompt)
	}
}

func TestExtractMemoryThroughNeverReadsPastTheBound(t *testing.T) {
	core, c := newMemoryCore(t)
	for _, bound := range []MemoryPosition{{}, {RunID: "R1"}, {RunID: "R9", Sequence: 1}} {
		if _, err := c.ExtractMemoryThrough(t.Context(), memoryWorkspace, "S1", bound); !errors.Is(err, protocol.ErrInvalid) && !errors.Is(err, protocol.ErrProtocol) {
			t.Fatalf("bound %+v was taken: %v", bound, err)
		}
	}
	first, err := c.ExtractMemoryThrough(t.Context(), memoryWorkspace, "S1", MemoryPosition{RunID: "R1", Sequence: 1})
	if err != nil || first.RunID != "X1" || first.Through != (MemoryPosition{RunID: "R1", Sequence: 1}) {
		t.Fatalf("first bounded extraction %+v: %v", first, err)
	}
	again, err := c.ExtractMemoryThrough(t.Context(), memoryWorkspace, "S1", MemoryPosition{RunID: "R1", Sequence: 1})
	if err != nil || again.RunID != "" || len(core.submitted) != 1 {
		t.Fatalf("an extraction at its bound read past it: %+v (%d runs): %v", again, len(core.submitted), err)
	}
}

func memoryRecordJSON(id, typ, kind, state, content string) string {
	return `{"scope":"user","id":"` + id + `","revision":7,"content":"` + content + `","retracted":false,` +
		`"origin":{"kind":"memory_policy","run_id":"X1"},"updated_at":"2026-11-18T10:00:00Z","metadata":{"v":1,` +
		`"type":"` + typ + `","kind":"` + kind + `","state":"` + state + `","reason":"kept","sources":[{"workspace":"/work",` +
		`"run_id":"R1","sequence":1,"sha256":"` + digest64 + `","quote":"drafts","start":0,"end":6,"speaker":"owner"}]}}`
}

func serveLedger(core *memoryCore, queries *[]string) {
	type record struct{ id, typ, kind, state, reason string }
	records := []record{
		{"boundary-draft-files", "boundary", "explicit", "active", ""},
		{"preference-tables", "preference", "inferred", "held", "held"},
		{"preference-dark", "preference", "inferred", "active", ""},
		{"decision-guess", "decision", "inferred", "held", "held"},
		{"fact-split", "fact", "observed", "unresolved", "unresolved"},
		{"lesson-retry", "lesson", "inferred", "held", "expired"},
	}
	for i := range 200 {
		records = append(records, record{fmt.Sprintf("handoff-filler-%03d", i), "handoff", "observed", "active", ""})
	}
	core.handle = func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.URL.Path != "/v1/memory" || r.Method != http.MethodGet {
			return false
		}
		*queries = append(*queries, r.URL.RawQuery)
		inactive := r.URL.Query().Get("include_inactive") == "true"
		var entries, excluded []string
		for _, rec := range records {
			if rec.reason != "" {
				excluded = append(excluded, `{"scope":"user","id":"`+rec.id+`","revision":7,"reason":"`+rec.reason+`"}`)
				if !inactive {
					continue
				}
			}
			entries = append(entries, memoryRecordJSON(rec.id, rec.typ, rec.kind, rec.state, rec.id+" "+strings.Repeat("x", 300)))
		}
		_, _ = io.WriteString(w, `{"revision":9,"entries":[`+strings.Join(entries, ",")+`],"excluded":[`+strings.Join(excluded, ",")+`]}`)
		return true
	}
}

func promptRecords(t *testing.T, prompt string) []string {
	t.Helper()
	_, rest, ok1 := strings.Cut(prompt, "instead of adding duplicates):\n")
	records, _, ok2 := strings.Cut(rest, "\nConversation events:")
	if !ok1 || !ok2 || len(records) > memoryRecordsTextLimit {
		t.Fatalf("the records section is missing or over %d bytes (%d):\n%.400s", memoryRecordsTextLimit, len(records), prompt)
	}
	return strings.Split(strings.TrimSuffix(records, "\n"), "\n")
}

func recordLine(lines []string, name string) string {
	for _, line := range lines {
		if strings.Contains(line, `"name":"`+name+`"`) {
			return line
		}
	}
	return ""
}

func TestExtractMemoryListsHeldPresumptionsAndCountsAConfirmationOnce(t *testing.T) {
	core, c := newMemoryCore(t)
	var queries []string
	serveLedger(core, &queries)
	core.decide = func(runID string) (int, string) {
		return 0, `{"run_id":"` + runID + `","counts":{"presumed":1},"items":[{"index":0,"op":"revise",` +
			`"key":{"scope":"user","id":"preference-tables"},"status":"adopted","presumed":{"revision":8,` +
			`"sessions":["S0","S1"],"confirmed_in":"S1","evidence":[]}}]}`
	}
	result, err := c.ExtractMemory(t.Context(), memoryWorkspace, "S1")
	if err != nil {
		t.Fatal(err)
	}
	if len(queries) != 1 || !strings.Contains(queries[0], "include_inactive=true") {
		t.Fatalf("held records were not read: %v", queries)
	}
	lines := promptRecords(t, core.submitted[0].Prompt)
	for name, want := range map[string]string{"preference-tables": `"presumption":"held"`, "lesson-retry": `"presumption":"held"`,
		"preference-dark": `"presumption":"in use"`} {
		if line := recordLine(lines, name); !strings.Contains(line, want) {
			t.Errorf("%s is not listed with %s: %q", name, want, line)
		}
	}
	if recordLine(lines, "decision-guess") != "" || recordLine(lines, "fact-split") != "" ||
		strings.Contains(recordLine(lines, "boundary-draft-files"), "presumption") {
		t.Fatalf("an inactive record that is no presumption entered the prompt, or a stated record was marked:\n%s", strings.Join(lines[:5], "\n"))
	}
	if recordLine(lines, "handoff-filler-199") != "" {
		t.Fatal("the records were not cut at the budget")
	}
	if result.Memory != (protocol.MemoryChangeCounts{Corrected: 1, Presumed: 1}) || result.Memory.Line() != "memory corrected 1 · presumed 1 in use" {
		t.Fatalf("the confirmation was not counted: %+v %q", result.Memory, result.Memory.Line())
	}
	again, err := c.ExtractMemory(t.Context(), memoryWorkspace, "S1")
	if err != nil || again.RunID != "" || len(core.decided) != 2 || again.Memory != (protocol.MemoryChangeCounts{}) || again.Memory.Line() != "" {
		t.Fatalf("a retried decision was counted again: %+v decided %v: %v", again, core.decided, err)
	}
}

func TestExtractMemoryPositionMovesOnlyOnSuccess(t *testing.T) {
	core, c := newMemoryCore(t)
	core.extraction = "failed"
	var ended *MemoryExtractionError
	if _, err := c.ExtractMemory(t.Context(), memoryWorkspace, "S1"); !errors.As(err, &ended) || ended.State != protocol.Failed {
		t.Fatalf("a failed extraction run was not reported: %v", err)
	}
	if len(core.decided) != 0 {
		t.Fatal("a failed extraction run was decided")
	}
	core.extraction = "completed"
	core.decide = func(runID string) (int, string) {
		if runID == "X2" {
			return http.StatusBadRequest, `{"error":"memory proposal requires version 2","code":"invalid"}`
		}
		return 0, ""
	}
	var refused *HTTPError
	if _, err := c.ExtractMemory(t.Context(), memoryWorkspace, "S1"); !errors.As(err, &refused) || refused.Status != http.StatusBadRequest {
		t.Fatalf("a refused proposal was not reported: %v", err)
	}
	result, err := c.ExtractMemory(t.Context(), memoryWorkspace, "S1")
	if err != nil || len(core.submitted) != 3 || !strings.HasPrefix(core.submitted[2].Prompt,
		"Biv memory extraction v1 session=S1 from=start through=R1:5\n") || result.Through != (MemoryPosition{RunID: "R1", Sequence: 5}) {
		t.Fatalf("a failed extraction moved the position: %+v %v", result, err)
	}

	core.addRun("R2", "S1", 2, "completed", []map[string]any{
		{"kind": "message", "message": map[string]any{"role": "user", "content": "더"}, "owner": map[string]any{}}})
	core.decide = func(runID string) (int, string) {
		if runID == "X4" {
			return http.StatusServiceUnavailable, `{"error":"busy"}`
		}
		return 0, ""
	}
	if _, err := c.ExtractMemory(t.Context(), memoryWorkspace, "S1"); err == nil || len(core.submitted) != 4 {
		t.Fatalf("an unreachable decision was not reported: %v", err)
	}
	core.decide = nil
	if _, err := c.ExtractMemory(t.Context(), memoryWorkspace, "S1"); err != nil || len(core.submitted) != 4 ||
		core.decided[len(core.decided)-1] != "X4" {
		t.Fatalf("an undecided span was extracted again instead of decided: %d runs: %v", len(core.submitted), err)
	}
}

func TestLatestSessionIsTheNewestConversation(t *testing.T) {
	core, c := newMemoryCore(t)
	core.addRun("N1", "S2", 1, "completed", nil)
	if latest, err := c.LatestSession(t.Context(), memoryWorkspace); err != nil || latest != "S2" {
		t.Fatalf("latest session %q: %v", latest, err)
	}
}

func TestExtractMemoryShowsTheIdentityAndSendsTheDraftAsBaseline(t *testing.T) {
	core, c := newMemoryCore(t)
	core.decide = func(string) (int, string) { return http.StatusServiceUnavailable, `{"error":"busy"}` }
	if _, err := c.ExtractMemory(t.Context(), memoryWorkspace, "S1"); err == nil {
		t.Fatal("a lost decision was not reported")
	}
	core.decide = nil
	if _, err := c.ExtractMemory(t.Context(), memoryWorkspace, "S1"); err != nil || len(core.submitted) != 1 {
		t.Fatalf("the completed extraction was not decided again: %d runs: %v", len(core.submitted), err)
	}
	r := core.submitted[0]
	if r.Instructions != protocol.MemoryExtractionInstructions() || !strings.Contains(r.Prompt, "\n"+protocol.IdentityDraft+"\n") {
		t.Fatalf("the extraction does not show the built-in identity:\n%s", r.Prompt)
	}
	record := strings.Replace(memoryRecordJSON(protocol.IdentityName, "identity", "explicit", "active", "Biv clears the way"),
		`"reason":"kept"`, `"reason":"kept","detail":"I am Biv, a careful sapper."`, 1)
	core.handle = func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.URL.Path != "/v1/memory" || r.Method != http.MethodGet {
			return false
		}
		_, _ = io.WriteString(w, `{"revision":9,"entries":[`+record+`]}`)
		return true
	}
	core.addRun("R2", "S1", 2, "completed", []map[string]any{
		{"kind": "message", "message": map[string]any{"role": "user", "content": "more"}, "owner": map[string]any{}}})
	if _, err := c.ExtractMemory(t.Context(), memoryWorkspace, "S1"); err != nil || len(core.submitted) != 2 {
		t.Fatalf("the next span was not extracted: %d runs: %v", len(core.submitted), err)
	}
	if p := core.submitted[1].Prompt; !strings.Contains(p, "\nI am Biv, a careful sapper.\n") || strings.Contains(p, protocol.IdentityDraft) {
		t.Fatalf("the extraction does not show the identity record:\n%s", p)
	}
	if _, err := c.DecideMemory(t.Context(), core.decided[len(core.decided)-1]); err != nil {
		t.Fatal(err)
	}
	if len(core.baselines) < 4 || slices.ContainsFunc(core.baselines, func(b string) bool { return b != protocol.IdentityDraft }) {
		t.Fatalf("a decision went without the built-in identity as baseline: %d of %d", len(core.baselines),
			len(slices.DeleteFunc(slices.Clone(core.baselines), func(b string) bool { return b != protocol.IdentityDraft })))
	}
}

func TestExtractMemoryListsSelfLessonsForARevise(t *testing.T) {
	self := func(id, side, kind, state string) string {
		return strings.Replace(memoryRecordJSON(id, "lesson", kind, state, id), `"type":"lesson",`,
			`"type":"lesson","subject":"self","side":"`+side+`",`, 1)
	}
	core, c := newMemoryCore(t)
	var queries []string
	core.handle = func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.URL.Path != "/v1/memory" || r.Method != http.MethodGet {
			return false
		}
		queries = append(queries, r.URL.RawQuery)
		_, _ = io.WriteString(w, `{"revision":9,"entries":[`+strings.Join([]string{
			self("lesson-twin-docs", "improve", "inferred", "active"),
			self("lesson-pinned-checks", "sustain", "inferred", "held"),
			self("lesson-old-habit", "improve", "explicit", "active"),
			memoryRecordJSON("preference-tables", "preference", "inferred", "held", "preference-tables"),
			memoryRecordJSON("lesson-retry", "lesson", "observed", "active", "lesson-retry"),
		}, ",")+`],"excluded":[{"scope":"user","id":"lesson-pinned-checks","revision":7,"reason":"held"},`+
			`{"scope":"user","id":"lesson-old-habit","revision":7,"reason":"aged"},`+
			`{"scope":"user","id":"preference-tables","revision":7,"reason":"held"}]}`)
		return true
	}
	if _, err := c.ExtractMemory(t.Context(), memoryWorkspace, "S1"); err != nil {
		t.Fatal(err)
	}
	r := core.submitted[0]
	lines := promptRecords(t, r.Prompt)
	held, aged, active := recordLine(lines, "lesson-pinned-checks"), recordLine(lines, "lesson-old-habit"), recordLine(lines, "lesson-twin-docs")
	if len(queries) != 1 || !strings.Contains(queries[0], "include_inactive=true") || r.Instructions != protocol.MemoryExtractionInstructions() {
		t.Fatalf("the extraction did not read inactive records or lacks the self instructions: %q", queries)
	}
	for name, line := range map[string]string{"held": held, "aged": aged, "active": active} {
		if !strings.Contains(line, `"subject":"self"`) || !strings.Contains(line, `"side":"`) || strings.Contains(line, "presumption") {
			t.Errorf("the %s self lesson is not listed as one: %q", name, line)
		}
	}
	if table := recordLine(lines, "preference-tables"); !strings.Contains(table, `"presumption":"held"`) ||
		strings.Contains(recordLine(lines, "lesson-retry"), "subject") {
		t.Errorf("other records changed: %q", lines)
	}
}
