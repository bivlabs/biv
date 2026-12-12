package client

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestWorkspacePathsAsksForAnAtQueryOrOneFolder(t *testing.T) {
	var asked []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.RequestURI())
		_, _ = io.WriteString(w, `{"paths":[{"path":"internal/tui","dir":true},{"path":"internal/tui/render.go","dir":false}]}`)
	}))
	t.Cleanup(server.Close)
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
	}}
	t.Cleanup(transport.CloseIdleConnections)
	c := &Client{http: &http.Client{Transport: transport}}
	paths, err := c.WorkspacePaths(t.Context(), "/work", protocol.WorkspacePathQuery{Query: "tui ren", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(paths, []protocol.WorkspacePath{{Path: "internal/tui", Dir: true}, {Path: "internal/tui/render.go"}}) {
		t.Fatalf("paths %+v", paths)
	}
	if _, err := c.WorkspacePaths(t.Context(), "/work", protocol.WorkspacePathQuery{Folder: true, Prefix: "RE"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"GET /v1/workspaces/paths?limit=5&query=tui+ren&workspace=%2Fwork",
		"GET /v1/workspaces/paths?dir=&prefix=RE&workspace=%2Fwork"}
	if !slices.Equal(asked, want) {
		t.Fatalf("asked %q", asked)
	}
}
