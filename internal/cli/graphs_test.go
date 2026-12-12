package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func graphFixture(t *testing.T) (protocol.GraphRequest, string) {
	t.Helper()
	request := protocol.GraphRequest{RequestID: "graph-once", Nodes: []protocol.GraphNode{
		{Task: protocol.GraphTask{RequestID: "a", Prompt: "inspect", Mode: "plan", MaxTurns: 1, MaxTokens: 64, Timeout: 10}},
		{Task: protocol.GraphTask{RequestID: "b", Prompt: "summarize", Mode: "plan", MaxTurns: 1, MaxTokens: 0, Timeout: 10}, After: []string{"a"}},
	}}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	view := fmt.Sprintf(`{"id":"G1","parent_run_id":"P1","root_run_id":"P1","request":%s,"nodes":[{"id":"a","task_request_id":"graph:G1:a","run_id":"A1","state":"waiting"},{"id":"b","after":["a"],"task_request_id":"graph:G1:b","run_id":"B1","state":"waiting"}],"state":"waiting","future":{"n":9007199254740993}}`, body)
	return request, view
}

func TestGraphCLIKeepsOriginalAdmissionAndObservedCancellationState(t *testing.T) {
	request, view := graphFixture(t)
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	event := `{"run_id":"P1","sequence":3,"kind":"graph_submitted","graph":` + view + `,"future":9007199254740995}`
	cancelling := strings.Replace(view, `"state":"waiting","future"`, `"state":"waiting","cancel_requested":true,"future"`, 1)
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/runs/P1/graphs":
			var got protocol.GraphRequest
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got.Validate() != nil || got.RequestID != request.RequestID {
				t.Errorf("graph request: %+v %v", got, err)
			}
			sendJSON(t, w, event)
		case "GET /v1/runs/P1/graphs":
			sendJSON(t, w, "["+view+"]")
		case "GET /v1/runs/P1/graphs/G1":
			sendJSON(t, w, view)
		case "POST /v1/runs/P1/graphs/G1/cancel":
			sendJSON(t, w, cancelling)
		default:
			t.Errorf("unexpected graph operation: %s %s", r.Method, r.URL)
			w.WriteHeader(404)
		}
	})
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"graph", "submit", "--json", string(body), "P1"}, event},
		{[]string{"graph", "list", "P1"}, "[" + view + "]"},
		{[]string{"graph", "status", "P1", "G1"}, view},
		{[]string{"graph", "cancel", "P1", "G1"}, cancelling},
	} {
		output, err := h.run(bounded(t), tc.args...)
		if err != nil {
			t.Fatal(err)
		}
		equalJSON(t, output, tc.want)
	}
}

func TestGraphClientRejectsChangedRequestAndFalseCompletion(t *testing.T) {
	request, view := graphFixture(t)
	for _, changed := range []string{
		strings.Replace(view, `"prompt":"inspect"`, `"prompt":"different"`, 1),
		strings.Replace(view, `"after":["a"]`, `"after":[]`, 1),
		strings.ReplaceAll(view, `"parent_run_id":"P1"`, `"parent_run_id":"OTHER"`),
		strings.Replace(view, `"run_id":"B1"`, `"run_id":"A1"`, 1),
		strings.Replace(view, `"state":"waiting","future"`, `"state":"completed","future"`, 1),
	} {
		h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
			sendJSON(t, w, `{"run_id":"P1","sequence":3,"kind":"graph_submitted","graph":`+changed+`}`)
		})
		if _, err := client.New(h.socket).SubmitGraph(bounded(t), "P1", request); !errors.Is(err, protocol.ErrProtocol) {
			t.Fatalf("changed graph receipt accepted: %v", err)
		}
	}
}

func TestGraphPreflightRejectsCyclesDuplicatesAndReadOnlyEscalation(t *testing.T) {
	request, _ := graphFixture(t)
	var calls atomic.Int32
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(500) })
	for _, mutate := range []func(*protocol.GraphRequest){
		func(r *protocol.GraphRequest) { r.Nodes[0].After = []string{"b"} },
		func(r *protocol.GraphRequest) { r.Nodes[1].After = []string{"missing"} },
		func(r *protocol.GraphRequest) { r.Nodes[1].Task.RequestID = "a" },
		func(r *protocol.GraphRequest) { r.Nodes[0].Task.AllowExec = true },
		func(r *protocol.GraphRequest) { r.Nodes[0].Task.MaxTokens = -1 },
		func(r *protocol.GraphRequest) { r.Nodes[0].Task.MaxTokens = protocol.MaxOutputTokens + 1 },
	} {
		copy := request
		copy.Nodes = append([]protocol.GraphNode(nil), request.Nodes...)
		mutate(&copy)
		if _, err := client.New(h.socket).SubmitGraph(bounded(t), "P1", copy); !errors.Is(err, protocol.ErrInvalid) {
			t.Fatalf("invalid graph passed preflight: %v", err)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid graph reached runtime: %d", calls.Load())
	}
}
