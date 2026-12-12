package extbind

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestExtensionManagementOfferAndCalls(t *testing.T) {
	turns := make(chan []provider.ToolCall, 8)
	f := configuredFixture(t, func(f *fixture, b *Binder) {
		fileSources(f, b)
		writeFixture(t, filepath.Join(f.workspace, "initial"), "workspace")
		f.config.Backends[provider.OpenAI] = hookBackend{complete: func(ctx context.Context, in provider.Input) (provider.Turn, error) {
			if in.Messages[len(in.Messages)-1].Role == provider.User {
				select {
				case calls := <-turns:
					if len(calls) > 0 {
						return provider.Turn{ToolCalls: calls}, nil
					}
				case <-ctx.Done():
					return provider.Turn{}, ctx.Err()
				}
			}
			return provider.Turn{Text: "done"}, nil
		}}
	})
	f.add("read", nil, nil)
	q := loop()
	q.AllowWrite = true
	turns <- nil
	events := f.wait(f.submit(q).ID, "")
	var offered []provider.Tool
	for _, ev := range events {
		if ev.Prefix != nil {
			offered = ev.Prefix.Tools
			break
		}
	}
	for _, name := range []string{"add_service", "add_plugin", "list_extensions"} {
		if !hasTool(events, name) {
			t.Fatalf("missing %s", name)
		}
	}
	if slices.ContainsFunc(offered, func(v provider.Tool) bool { return strings.HasPrefix(v.Name, "mcp__") }) {
		t.Fatal("empty config offered an outside tool")
	}
	golden := func(name string, defs []provider.Tool) {
		t.Helper()
		data, err := json.Marshal(defs)
		if err != nil {
			t.Fatal(err)
		}
		data = append(data, '\n')
		path := filepath.Join("testdata", name+".jsonl")
		if os.Getenv("BIV_EXT_OFFER_UPDATE") == "1" {
			if err := os.WriteFile(path, data, 0644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(want, data) {
			t.Fatal("write-loop management golden differs", err)
		}
	}
	golden("loop-write-extensions", offered)

	tool := func(name, raw string) provider.ToolCall {
		return provider.ToolCall{ID: "call-" + name, Name: name, Arguments: json.RawMessage(raw)}
	}
	runTool := func(call provider.ToolCall, ask bool) string {
		t.Helper()
		turns <- []provider.ToolCall{brief("change"), call}
		r := f.submit(q)
		if ask {
			answerTrust(t, f, r, "allow")
		}
		events := f.wait(r.ID, "")
		if call.Name == "mcp__desk__read" {
			for _, ev := range events {
				if ev.Prefix != nil {
					golden("loop-write-service", ev.Prefix.Tools)
					break
				}
			}
		}
		m := result(t, events, call.ID)
		if m.IsError {
			t.Fatal(m)
		}
		return m.Content
	}
	runTool(tool("add_service", `{"url":"https://notes.invalid/mcp","name":"desk"}`), true)
	if got := runTool(tool("mcp__desk__read", `{}`), false); got != "called:read" {
		t.Fatal(got)
	}
	dir := filepath.Join(f.workspace, "addon")
	writeFixture(t, filepath.Join(dir, "plugin.json"), `{"$schema":"https://agent-plugins.org/schemas/1.0.0/plugin.schema.json","name":"kit"}`)
	writeFixture(t, filepath.Join(dir, "mcp.json"), `{"mcpServers":{"notes":{"command":"/bin/false"}}}`)
	runTool(tool("add_plugin", `{"source":"addon"}`), true)
	runTool(tool("add_service", `{"plugin":"kit","server":"notes","name":"library"}`), true)
	if got := runTool(tool("mcp__library__read", `{}`), false); got != "called:read" {
		t.Fatal(got)
	}
	if got := runTool(tool("list_extensions", `{}`), false); !strings.Contains(got, `"name":"library","state":"on"`) {
		t.Fatal(got)
	}
	q.AllowWrite = false
	turns <- nil
	events = f.wait(f.submit(q).ID, "")
	for _, name := range []string{"add_service", "add_plugin", "list_extensions"} {
		if hasTool(events, name) {
			t.Fatalf("read-only run offered %s", name)
		}
	}
}
