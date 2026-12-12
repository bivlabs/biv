package server_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestOwnerQuitNeedsTheControlGrantAndTheWorkspaceScope(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	var runtime server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &runtime); err != nil ||
		!slices.Contains(runtime.Features, server.OwnerQuitFeature) {
		t.Fatal("owner quit capability missing", err)
	}
	a, b, c := canonicalTestWorkspace(t), canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	client := f.register(t, a, "read", "control")
	reader := f.register(t, c, "read")
	f.call(t, reader.Token, "POST", "/v1/workspaces/quit", core.Quit{RequestID: "no-control", Workspace: c}, 403)
	f.call(t, client.Token, "POST", "/v1/workspaces/quit", core.Quit{RequestID: "other", Workspace: b}, 403)
	var receipt core.QuitReceipt
	if err := json.Unmarshal(f.call(t, client.Token, "POST", "/v1/workspaces/quit", core.Quit{RequestID: "own", Workspace: a}, 200), &receipt); err != nil ||
		receipt.RequestID != "own" || receipt.Workspace != a || receipt.Sessions == nil || len(receipt.Sessions) != 0 {
		t.Fatalf("quit answered %+v: %v", receipt, err)
	}
}

func TestOwnerInputRoutesStayInsideTheCapabilityWorkspace(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	a, b := canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	client := f.register(t, a, "read", "control", "exec")
	f.call(t, client.Token, "POST", "/v1/shell", core.ShellRequest{RequestID: "other", Workspace: b, Command: "true"}, 403)
	f.call(t, client.Token, "POST", "/v1/shell", core.ShellRequest{RequestID: "own", Workspace: a, Command: "true"}, 202)
	c := canonicalTestWorkspace(t)
	noExec := f.register(t, c, "read", "control")
	f.call(t, noExec.Token, "POST", "/v1/shell", core.ShellRequest{RequestID: "no-exec", Workspace: c, Command: "true"}, 403)
	for _, path := range []string{"/v1/sessions/interrupt", "/v1/sessions/dequeue"} {
		f.call(t, client.Token, "POST", path, core.Recall{RequestID: "other", Workspace: b, SessionID: "SESSION"}, 403)
		f.call(t, client.Token, "POST", path, core.Recall{RequestID: "own", Workspace: a, SessionID: "NOSESSION"}, 404)
	}
	owner := f.register(t, "/", "read", "submit", "control")
	waitCapabilityRun(t, f.engine, f.submit(t, owner.Token, scopedRequest(b, "elsewhere")).ID)
	prompts := func(token, query string) string {
		var listed struct {
			Inputs []core.PastInput `json:"inputs"`
		}
		if err := json.Unmarshal(f.call(t, token, "GET", "/v1/inputs"+query, nil, 200), &listed); err != nil {
			t.Fatal(err)
		}
		var texts []string
		for _, input := range listed.Inputs {
			texts = append(texts, input.Workspace)
		}
		return strings.Join(texts, ",")
	}
	if got := prompts(client.Token, ""); got != "" {
		t.Fatalf("a client saw another workspace's input: %s", got)
	}
	if got := prompts(owner.Token, "?limit=5"); got != b {
		t.Fatalf("the owner saw %q", got)
	}
	f.call(t, owner.Token, "GET", "/v1/inputs?limit=0", nil, 400)
}
