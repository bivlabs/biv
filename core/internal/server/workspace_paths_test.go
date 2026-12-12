package server_test

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
)

func TestWorkspacePathsStayInsideTheCapabilityWorkspace(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	a, b := canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	if err := os.WriteFile(filepath.Join(a, "render.go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	client := f.register(t, a, "read")
	route := func(workspace, query string) string {
		return "/v1/workspaces/paths?workspace=" + url.QueryEscape(workspace) + query
	}
	f.call(t, client.Token, "GET", route(b, "&query=render"), nil, 403)
	var listed struct {
		Paths []core.WorkspacePath `json:"paths"`
	}
	if err := json.Unmarshal(f.call(t, client.Token, "GET", route(a, "&query=render"), nil, 200), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Paths) != 1 || listed.Paths[0] != (core.WorkspacePath{Path: "render.go"}) {
		t.Fatalf("listed %+v", listed.Paths)
	}
	f.call(t, client.Token, "GET", route(a, "&dir=.."), nil, 400)
	f.call(t, client.Token, "GET", route(a, "&limit=0"), nil, 400)
}
