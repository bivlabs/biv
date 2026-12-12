package claudecode

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestServeMCPInitializeVersions(t *testing.T) {
	route, err := os.ReadFile("testdata/route-initialize.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, request, want string }{
		{"route", strings.TrimSpace(string(route)), "2025-06-18"},
		{"unsupported gets newest supported", `{"id":1,"jsonrpc":"2.0","method":"initialize","params":{"protocolVersion":"unsupported"}}`, "2025-06-18"},
		{"empty uses default", `{"id":1,"jsonrpc":"2.0","method":"initialize","params":{"protocolVersion":""}}`, "2025-06-18"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			conn := struct {
				io.Reader
				io.Writer
			}{bytes.NewBufferString(tc.request + "\n"), &out}
			if err := serveMCP(conn, nil, nil, nil); err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			want := map[string]any{"jsonrpc": "2.0", "id": float64(1), "result": map[string]any{
				"protocolVersion": tc.want,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "biv", "version": "1"},
			}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("initialize reply = %s; want %v", out.Bytes(), want)
			}
		})
	}
}

func TestServeMCPLetsTheCoreToolResultsThroughWhole(t *testing.T) {
	client, server := net.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- serveMCP(server, []provider.Tool{{Name: "read_file", Description: "Read a file.", Parameters: json.RawMessage(`{"type":"object"}`)}}, nil, nil)
	}()
	if _, err := client.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Result struct {
			Tools []struct {
				Name string         `json:"name"`
				Meta map[string]any `json:"_meta"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.NewDecoder(client).Decode(&reply); err != nil {
		t.Fatal(err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	limits := map[string]any{}
	for _, tool := range reply.Result.Tools {
		limits[tool.Name] = tool.Meta["anthropic/maxResultSizeChars"]
	}
	if len(limits) != 2 || limits["read_file"] != float64(500_000) || limits[permissionTool] != nil {
		t.Fatalf("declared result sizes: %v", limits)
	}
}
