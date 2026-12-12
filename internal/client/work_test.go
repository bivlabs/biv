package client

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func workClient(t *testing.T) (*Client, *[]protocol.Request, *[]string) {
	t.Helper()
	var requests []protocol.Request
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/runs":
			var request protocol.Request
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				http.Error(w, "invalid request", http.StatusBadRequest)
				return
			}
			requests = append(requests, request)
			w.WriteHeader(http.StatusAccepted)
			if err := json.NewEncoder(w).Encode(map[string]any{"id": "work-run", "state": "running", "sequence": 1, "request": request}); err != nil {
				t.Error(err)
			}
		default:
			t.Errorf("ordinary work added a workflow operation: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected operation", http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
	}}
	t.Cleanup(transport.CloseIdleConnections)
	return &Client{http: &http.Client{Transport: transport}}, &requests, &paths
}

func TestUnifiedWorkUsesTheOriginalOrdinaryRequestWithoutAnIntakeGate(t *testing.T) {
	for _, planning := range []bool{false, true} {
		t.Run(map[bool]string{false: "work", true: "plan"}[planning], func(t *testing.T) {
			c, requests, paths := workClient(t)
			input := protocol.Request{RequestID: "request", SessionID: "existing-session", Provider: "openai", Auth: "oauth",
				Model: "fixture", Workspace: "/work", Mode: "work", Prompt: strings.Repeat("a", 70<<10),
				AllowWrite: true, AllowExec: true, OwnerInput: &protocol.OwnerInput{}, MaxTasks: 4, TaskTurns: 128}
			if planning {
				input.Mode, input.Investigation, input.AllowWrite = "plan", true, false
			}
			run, err := c.SubmitWork(t.Context(), input)
			if err != nil || run.ID != "work-run" || len(*requests) != 1 {
				t.Fatalf("ordinary work did not submit once: run=%+v requests=%d err=%v", run, len(*requests), err)
			}
			want := input
			want.Instructions = protocol.UnifiedWorkInstructions()
			if planning {
				want.Instructions = protocol.UnifiedPlanInstructions()
			}
			want.Instructions += "\n\n" + protocol.WorkDispositionInstructions
			want.WorkDisposition = protocol.WorkDispositionRequest{Version: 1}
			if !reflect.DeepEqual((*requests)[0], want) {
				t.Fatal("ordinary work changed its input, route, grants, source or budgets")
			}
			if input.Instructions != "" || input.Evidence != nil || input.Intent != nil {
				t.Fatal("ordinary submission mutated its caller")
			}
			for _, path := range *paths {
				if path != "POST /v1/runs" {
					t.Fatalf("ordinary work acquired an extra intake gate: %s", path)
				}
			}
		})
	}
}

func TestUnifiedWorkPreservesExplicitIntentEvidenceAndRestrictions(t *testing.T) {
	c, requests, _ := workClient(t)
	input := protocol.Request{RequestID: "request", Provider: "openai", Auth: "oauth", Model: "fixture",
		Workspace: "/work", Mode: "work", Prompt: "Inspect only.", Instructions: "Explicit application policy.",
		ApprovalPolicy: "ask", Intent: &protocol.IntentReference{ID: "intent", Revision: 3, SHA256: strings.Repeat("a", 64)},
		Evidence: &protocol.EvidenceScope{Paths: []string{"notes.txt"}}}
	if _, err := c.SubmitWork(t.Context(), input); err != nil {
		t.Fatal(err)
	}
	want := input
	want.Instructions += "\n\n" + protocol.WorkDispositionInstructions
	want.WorkDisposition = protocol.WorkDispositionRequest{Version: 1}
	if len(*requests) != 1 || !reflect.DeepEqual((*requests)[0], want) {
		t.Fatal("explicit selection, disabled children, or restricted grants changed")
	}
}

func TestUnifiedWorkRefusesProtectedOperations(t *testing.T) {
	for _, scenario := range []string{"goal", "source", "review", "memory", "plan-write", "extract", "import", "checks", "resume-fork"} {
		t.Run(scenario, func(t *testing.T) {
			c, requests, _ := workClient(t)
			input := protocol.Request{RequestID: "request", Provider: "openai", Auth: "oauth", Model: "fixture",
				Workspace: "/work", Mode: "work", Prompt: "Continue"}
			switch scenario {
			case "goal":
				input.Goal = &protocol.GoalReference{ID: "goal", OperationID: "operation"}
			case "source":
				input.SourceRunID, input.SourceSequence = "source", 2
			case "review":
				input.ReviewReference = &protocol.ReviewReference{RunID: "source", Sequence: 2, TargetSHA256: strings.Repeat("a", 64)}
			case "memory":
				input.MemoryScope = "workspace"
				input.MemoryGate = &protocol.RunMemoryGate{Point: protocol.GateScopeCheck}
			case "plan-write":
				input.Mode, input.AllowWrite = "plan", true
			case "extract":
				input.Mode, input.MaxTurns = "plan", 1
				input.MemoryExtraction = &protocol.MemoryExtraction{SessionID: "s", Sources: []protocol.MemorySourceRef{{RunID: "r", Sequence: 1}}}
			case "import":
				input.Import = &protocol.SessionImport{}
			case "checks":
				input.Checks = []protocol.GoalCheckCommand{{Argv: []string{"test"}}}
			case "resume-fork":
				input.WorkDisposition = protocol.WorkDispositionRequest{Version: 1, Resume: &protocol.PendingRef{RunID: "r", ReceiptSequence: 1, ReceiptSHA256: strings.Repeat("a", 64)}}
				input.Fork = &protocol.ForkReference{RunID: "r", Sequence: 2}
			}
			if _, err := c.SubmitWork(t.Context(), input); err == nil || len(*requests) != 0 {
				t.Fatalf("%s became ordinary execution: submissions=%d err=%v", scenario, len(*requests), err)
			}
		})
	}
}
