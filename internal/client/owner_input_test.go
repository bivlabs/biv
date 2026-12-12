package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestOwnerInputCallsFollowTheEngineContract(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.RequestURI()+" "+string(body))
		mu.Unlock()
		switch r.URL.Path {
		case "/v1/shell":
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"id":"P1","state":"running","owner":{"run_id":"shell","workspace":"/work"},`+
				`"request":{"request_id":"bang","argv":["/bin/sh","-c","ls"],"timeout_seconds":0},"exit_code":null,"dropped_bytes":0,"sequence":1}`)
		case "/v1/inputs":
			_, _ = io.WriteString(w, `{"inputs":[{"text":"hello","kind":"prompt","time":"2026-11-13T09:00:00Z","workspace":"/work","session_id":"S","run_id":"R"}]}`)
		case "/v1/sessions/interrupt", "/v1/sessions/dequeue":
			var in protocol.RecallRequest
			_ = json.Unmarshal(body, &in)
			if in.RequestID == "wrong" {
				in.RequestID = "other"
			}
			_ = json.NewEncoder(w).Encode(protocol.RecallReceipt{RequestID: in.RequestID, RunID: "R",
				Stopped: r.URL.Path == "/v1/sessions/interrupt", Inputs: []protocol.RecalledInput{{Source: "steer", RequestID: "s1", Text: "first"}}})
		case "/v1/workspaces/quit":
			var in protocol.WorkspaceQuitRequest
			_ = json.Unmarshal(body, &in)
			if in.RequestID == "wrong" {
				in.RequestID = "other"
			}
			_ = json.NewEncoder(w).Encode(protocol.WorkspaceQuitReceipt{
				RequestID: in.RequestID, Workspace: in.Workspace,
				Sessions:     []protocol.WorkspaceQuitSession{{SessionID: "S", RunID: "R", Stopped: true, Inputs: []protocol.RecalledInput{{Source: "steer", RequestID: "s1", Text: "first"}}}},
				PausedQueues: []string{}, PausedGoals: []string{},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
	}}
	defer transport.CloseIdleConnections()
	c := &Client{http: &http.Client{Transport: transport}}
	process, err := c.StartShell(t.Context(), protocol.ShellRequest{RequestID: "bang", Workspace: "/work", Command: "ls"})
	if err != nil || process.ID != "P1" || process.Owner.RunID != "shell" {
		t.Fatalf("start shell gave %+v: %v", process, err)
	}
	if _, err := c.StartShell(t.Context(), protocol.ShellRequest{RequestID: "empty", Workspace: "/work", Command: " "}); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("an empty command was sent: %v", err)
	}
	inputs, err := c.PastInputs(t.Context(), 50)
	if err != nil || len(inputs) != 1 || inputs[0].Text != "hello" || inputs[0].Kind != "prompt" {
		t.Fatalf("past inputs gave %+v: %v", inputs, err)
	}
	recall := protocol.RecallRequest{RequestID: "esc", Workspace: "/work", SessionID: "S"}
	stopped, err := c.Interrupt(t.Context(), recall)
	if err != nil || !stopped.Stopped || len(stopped.Inputs) != 1 || stopped.Inputs[0].Text != "first" {
		t.Fatalf("interrupt gave %+v: %v", stopped, err)
	}
	kept, err := c.Dequeue(t.Context(), recall)
	if err != nil || kept.Stopped {
		t.Fatalf("dequeue gave %+v: %v", kept, err)
	}
	recall.RequestID = "wrong"
	if _, err := c.Interrupt(t.Context(), recall); !errors.Is(err, protocol.ErrProtocol) {
		t.Fatalf("a receipt for another recall was accepted: %v", err)
	}
	quitReq := protocol.WorkspaceQuitRequest{RequestID: "quit-1", Workspace: "/work"}
	quitReceipt, err := c.QuitWorkspace(t.Context(), quitReq)
	if err != nil || quitReceipt.Workspace != "/work" || len(quitReceipt.Sessions) != 1 || !quitReceipt.Sessions[0].Stopped {
		t.Fatalf("workspace quit gave %+v: %v", quitReceipt, err)
	}
	if _, err := c.QuitWorkspace(t.Context(), protocol.WorkspaceQuitRequest{RequestID: "bad", Workspace: "relative"}); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("a relative workspace quit was sent: %v", err)
	}
	quitReq.RequestID = "wrong"
	if _, err := c.QuitWorkspace(t.Context(), quitReq); !errors.Is(err, protocol.ErrProtocol) {
		t.Fatalf("a receipt for another workspace quit was accepted: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{
		`POST /v1/shell {"request_id":"bang","workspace":"/work","command":"ls"}`,
		`GET /v1/inputs?limit=50 `,
		`POST /v1/sessions/interrupt {"request_id":"esc","workspace":"/work","session_id":"S"}`,
		`POST /v1/sessions/dequeue {"request_id":"esc","workspace":"/work","session_id":"S"}`,
	}
	wantQuit := `POST /v1/workspaces/quit {"request_id":"quit-1","workspace":"/work"}`
	if len(calls) != 7 || strings.Join(calls[:4], "\n") != strings.Join(want, "\n") || calls[5] != wantQuit {
		t.Fatalf("the engine saw:\n%s", strings.Join(calls, "\n"))
	}
}

func TestARequestNamesAtMostSixteenDistinctShellResults(t *testing.T) {
	request := protocol.Request{RequestID: "r", Provider: "openai", Auth: "oauth", Model: "m", Workspace: "/work",
		Mode: "work", Prompt: "go", MaxTokens: 100, Timeout: 30, ShellResults: []string{"P1", "P2"}}
	if err := request.Validate(); err != nil {
		t.Fatal(err)
	}
	request.ShellResults = []string{"P1", "P1"}
	if err := request.Validate(); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("a repeated process was accepted: %v", err)
	}
	request.ShellResults = make([]string, protocol.MaxShellResults+1)
	for i := range request.ShellResults {
		request.ShellResults[i] = "P" + strings.Repeat("x", i+1)
	}
	if err := request.Validate(); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("17 shell results were accepted: %v", err)
	}
}
