package cli_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestBuildFromPlanPreservesSourceAndExplicitCallerChoices(t *testing.T) {
	workspace := t.TempDir()
	const proposal = `{"version":1,"steps":[{"id":"check","title":"Check the parser","verification":true}]}`
	content, err := json.Marshal("```biv-plan\n" + proposal + "\n```")
	if err != nil {
		t.Fatal(err)
	}
	origin := fmt.Sprintf(`{"id":"recce_1","state":"completed","sequence":3,"request":{"mode":"plan","provider":"openai","model":"origin-model","workspace":%q}}`, workspace)
	opening := strings.Replace(origin, `"state":"completed","sequence":3`, `"state":"running","sequence":1`, 1)
	source := fmt.Sprintf(`{"sequence":2,"run_id":"recce_1","kind":"message","message":{"role":"assistant","content":%s}}`, content)
	submitted := make(chan map[string]json.RawMessage, 1)
	var writes atomic.Int32
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/runs/recce_1":
			if r.Method != http.MethodGet {
				t.Error("source lookup mutated runtime")
			}
			sendJSON(t, w, origin)
		case "/v1/runs/recce_1/events":
			if r.Method != http.MethodGet || r.URL.RawQuery != "after=0" {
				t.Errorf("unexpected source replay: %s %s", r.Method, r.URL)
			}
			sendJSON(t, w, `{"sequence":1,"run_id":"recce_1","kind":"state","run":`+opening+"}\n"+source+"\n"+`{"sequence":3,"run_id":"recce_1","kind":"state","run":`+origin+"}\n")
		case "/v1/runs":
			if r.Method != http.MethodPost {
				t.Error("Work was not explicitly submitted")
			}
			writes.Add(1)
			var request map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
			}
			submitted <- request
			w.WriteHeader(http.StatusAccepted)
			sendJSON(t, w, `{"id":"build_1","state":"running","sequence":1,"request":{"source_run_id":"recce_1","source_sequence":2},"future":"kept"}`)
		default:
			t.Errorf("unexpected operation: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	output, err := h.run(bounded(t), "run", "--provider", "anthropic", "--auth", "api-key",
		"--model", "build-model", "--workspace", workspace, "--prompt", "Implement only the requested parser fix.",
		"--session", "chosen-session", "--request-id", "build-request", "--from-plan", "recce_1",
		"--allow-write=false", "--allow-exec=false", "--detach")
	if err != nil {
		t.Fatal(err)
	}
	equalJSON(t, output, `{"id":"build_1","state":"running","sequence":1,"request":{"source_run_id":"recce_1","source_sequence":2},"future":"kept"}`)
	request := <-submitted
	for key, want := range map[string]string{
		"source_run_id": `"recce_1"`, "source_sequence": "2",
		"provider": `"anthropic"`, "auth": `"api-key"`, "model": `"build-model"`,
		"session_id": `"chosen-session"`, "request_id": `"build-request"`,
		"mode": `"work"`, "allow_write": "false", "allow_exec": "false",
	} {
		if string(request[key]) != want {
			t.Errorf("%s = %s, want %s", key, request[key], want)
		}
	}
	if _, exists := request["allow_memory_write"]; exists || writes.Load() != 1 {
		t.Fatal("plan added a grant or duplicate submission")
	}
	if string(request["prompt"]) != `"Implement only the requested parser fix."` || string(request["source_context"]) != "true" {
		t.Fatalf("caller task was changed or the plan is not referenced for the core to render: prompt %s source_context %s",
			request["prompt"], request["source_context"])
	}
}

func TestSourceSequenceRemainsExactInSubmittedRequest(t *testing.T) {
	received := make(chan json.RawMessage, 1)
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		var request map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		received <- request["source_sequence"]
		sendJSON(t, w, `{"id":"r","state":"running","sequence":1}`)
	})
	_, err := client.New(h.socket).Submit(bounded(t), protocol.Request{RequestID: "source-reference",
		Provider: "openai", Auth: "api-key", Model: "fixture", Prompt: "task", Workspace: t.TempDir(),
		Mode: "work", MaxTurns: 1, MaxTokens: 64, Timeout: 10,
		SourceRunID: "source", SourceSequence: 9007199254740993})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case value := <-received:
		if string(value) != "9007199254740993" {
			t.Fatalf("source cursor lost integer precision: %s", value)
		}
	default:
		t.Fatal("source request was not received")
	}
}

func TestBuildFromInvalidOrCrossWorkspacePlanNeverSubmits(t *testing.T) {
	workspace := t.TempDir()
	for _, tc := range []struct {
		name, workspace, state, text string
	}{
		{"other workspace", t.TempDir(), "completed", "unused"},
		{"failed source", workspace, "failed", "unused"},
		{"missing plan", workspace, "completed", "No plan block"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := tc.text
			if tc.name == "other workspace" {
				text = "```biv-plan\n" + `{"version":1,"steps":[{"id":"one","title":"Inspect"}]}` + "\n```"
			}
			content, err := json.Marshal(text)
			if err != nil {
				t.Fatal(err)
			}
			var writes atomic.Int32
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					writes.Add(1)
					http.Error(w, "must not submit", http.StatusInternalServerError)
					return
				}
				receipt := fmt.Sprintf(`{"id":"recce_1","state":%q,"sequence":2,"request":{"mode":"plan","workspace":%q}}`, tc.state, tc.workspace)
				if strings.HasSuffix(r.URL.Path, "/events") {
					sendJSON(t, w, fmt.Sprintf("{\"sequence\":1,\"run_id\":\"recce_1\",\"kind\":\"message\",\"message\":{\"role\":\"assistant\",\"content\":%s}}\n", content)+
						`{"sequence":2,"run_id":"recce_1","kind":"state","run":`+receipt+"}\n")
				} else {
					sendJSON(t, w, receipt)
				}
			})
			output, err := h.run(bounded(t), "run", "--provider", "openai", "--auth", "api-key", "--model", "chosen",
				"--workspace", workspace, "--prompt", "task", "--from-plan", "recce_1", "--detach")
			if err == nil || len(output) != 0 || writes.Load() != 0 {
				t.Fatalf("invalid plan caused a Work: %v %s writes=%d", err, output, writes.Load())
			}
		})
	}
}
