package tools_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

type routeMapResult struct {
	Routes []struct {
		Pattern string
		Callers []struct{ Path, Link string }
	}
	Total int `json:"routes_total"`
	Note  string
}

func routeMapOf(t *testing.T, files map[string]string, prefix string) (routeMapResult, string) {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, err := tools.BoundWorkspaceForTest(t, tools.Executor{Workspace: dir}).Execute(t.Context(), provider.ToolCall{Name: "route_map",
		Arguments: json.RawMessage(`{"path":".","prefix":"` + prefix + `"}`)})
	if err != nil {
		t.Fatal(err)
	}
	var got routeMapResult
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	return got, out
}

func TestRouteMapLinksRoutesToThePathsThatNameThem(t *testing.T) {
	got, out := routeMapOf(t, map[string]string{
		"server/server.go": "package server\n\nimport \"net/http\"\n\nfunc routes(mux *http.ServeMux, h http.HandlerFunc) {\n" +
			"\tmux.HandleFunc(\"GET /v1/runs/{id}\", h)\n\tmux.HandleFunc(\"GET /v1/runs/{id}/events\", h)\n\tmux.HandleFunc(\"/v1/health\", h)\n}\n",
		"client/client.go": "package client\n\nimport \"fmt\"\n\nfunc paths(id, v, n string) []string {\n" +
			"\treturn []string{\"/v1/runs/\" + id, fmt.Sprintf(\"/v1/runs/%s\", id),\n" +
			"\t\t\"/v1/runs/\" + id + \"/events?after=\" + n, \"/v1/health?verbose=\" + v, \"/v1/runs/\", \"/v1/other\"}\n}\n",
		"client/client_test.go": "package client\n\nvar ignored = \"/v1/health\"\n",
	}, "/v1/")
	links := map[string][]string{}
	for _, route := range got.Routes {
		for _, caller := range route.Callers {
			links[route.Pattern] = append(links[route.Pattern], caller.Path+" "+caller.Link)
		}
	}
	want := map[string][]string{
		"/v1/health":               {"/v1/health extracted"},
		"GET /v1/runs/{id}":        {"/v1/runs/* inferred", "/v1/runs/%s inferred"},
		"GET /v1/runs/{id}/events": {"/v1/runs/*/events inferred"},
	}
	if len(got.Routes) != 3 || got.Total != 3 || !reflect.DeepEqual(links, want) {
		t.Fatalf("route map: %s", out)
	}
}

func TestRouteMapCutsABroadMapShort(t *testing.T) {
	var server strings.Builder
	server.WriteString("package server\n\nimport \"net/http\"\n\nfunc routes(mux *http.ServeMux, h http.HandlerFunc) {\n")
	for i := range 600 {
		fmt.Fprintf(&server, "\tmux.HandleFunc(\"GET /v1/area/route-%03d/{id}\", h)\n", i)
	}
	server.WriteString("}\n")
	got, out := routeMapOf(t, map[string]string{"server/server.go": server.String()}, "/v1/")
	if len(out) > 32<<10 || got.Total != 600 || len(got.Routes) == 0 || len(got.Routes) >= 600 ||
		!strings.Contains(got.Note, "narrower prefix") {
		t.Fatalf("a broad map was not cut short: %d bytes, %d of %d routes, note %q", len(out), len(got.Routes), got.Total, got.Note)
	}
}
