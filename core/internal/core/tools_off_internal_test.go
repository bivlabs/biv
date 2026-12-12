package core

import (
	"testing"

	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

func TestToolsOffDropsByWhatAToolDeclares(t *testing.T) {
	builtin := func(id string) registry.Source { return registry.Source{Kind: registry.Builtin, ID: id} }
	mcp, plugin := registry.Source{Kind: registry.MCP, ID: "svc"}, registry.Source{Kind: registry.Plugin, ID: "pack"}
	for _, c := range []struct {
		group, name string
		source      registry.Source
		effects     registry.Effects
		opaque      bool
		drops       bool
	}{
		{protocol.ToolGroupChanges, "read_file", builtin("workspace"), registry.Read, false, false},
		{protocol.ToolGroupChanges, "write_file", builtin("workspace"), registry.Write, false, true},
		{protocol.ToolGroupChanges, "run_command", builtin("workspace"), 0, true, true},
		{protocol.ToolGroupChanges, "read_source", builtin("research"), registry.Outbound, true, false},
		{protocol.ToolGroupChanges, "search_web", builtin("browser"), registry.Outbound, true, false},
		{protocol.ToolGroupChanges, "read_page", builtin("browser"), registry.Outbound, true, false},
		{protocol.ToolGroupChanges, "show_in_browser", builtin("browser"), registry.Outbound, false, true},
		{protocol.ToolGroupChanges, "browser_open", builtin("browser"), registry.Read | registry.Outbound, true, true},
		{protocol.ToolGroupChanges, "search_web", mcp, registry.Outbound, false, true},
		{protocol.ToolGroupChanges, "mcp__svc__look", mcp, registry.Read, false, false},
		{protocol.ToolGroupChanges, "ask_user", builtin("question"), registry.Write, false, false},
		{protocol.ToolGroupChanges, "ask_user", mcp, registry.Write, false, true},
		{protocol.ToolGroupChanges, "set_brief", builtin("loop"), registry.Write, false, false},
		{protocol.ToolGroupChanges, "set_todo", builtin("loop"), registry.Write, false, false},
		{protocol.ToolGroupChanges, "skill_select", builtin("skill"), registry.Write, false, false},
		{protocol.ToolGroupChanges, "set_brief", mcp, registry.Write, false, true},
		{protocol.ToolGroupChanges, "memory_update", builtin("memory"), registry.Write, false, true},
		{protocol.ToolGroupBrowser, "browser_open", builtin("browser"), registry.Read | registry.Outbound, true, true},
		{protocol.ToolGroupBrowser, "search_web", builtin("browser"), registry.Outbound, true, true},
		{protocol.ToolGroupBrowser, "read_source", builtin("research"), registry.Outbound, true, false},
		{protocol.ToolGroupBrowser, "mcp__svc__look", mcp, registry.Outbound, false, false},
		{protocol.ToolGroupWeb, "read_source", builtin("research"), registry.Outbound, true, true},
		{protocol.ToolGroupWeb, "mcp__svc__look", mcp, registry.Outbound, false, true},
		{protocol.ToolGroupWeb, "write_file", builtin("workspace"), registry.Write, false, false},
		{protocol.ToolGroupOutside, "mcp__svc__look", mcp, registry.Outbound, false, true},
		{protocol.ToolGroupOutside, "pack_tool", plugin, registry.Read, false, true},
		{protocol.ToolGroupOutside, "browser_open", builtin("browser"), registry.Read | registry.Outbound, true, false},
	} {
		off := &ToolsOff{Groups: []string{c.group}}
		if got := off.drops(c.name, c.source, c.effects, c.opaque); got != c.drops {
			t.Fatalf("%s drops %s: %t, want %t", c.group, c.name, got, c.drops)
		}
		if (*ToolsOff)(nil).drops(c.name, c.source, c.effects, c.opaque) {
			t.Fatalf("no groups dropped %s", c.name)
		}
	}
	for _, c := range []struct {
		group         string
		search, image bool
	}{
		{protocol.ToolGroupChanges, true, false},
		{protocol.ToolGroupBrowser, true, true},
		{protocol.ToolGroupWeb, false, true},
		{protocol.ToolGroupOutside, true, true},
	} {
		r := Request{ToolsOff: &ToolsOff{Groups: []string{c.group}}}
		if hostedAllowed(r, "search_web") != c.search || hostedAllowed(r, "image_generation") != c.image {
			t.Fatalf("%s: hosted search %t, images %t", c.group, hostedAllowed(r, "search_web"), hostedAllowed(r, "image_generation"))
		}
		r.ToolMask = &ToolMask{}
		if hostedAllowed(r, "search_web") || hostedAllowed(r, "image_generation") {
			t.Fatalf("%s widened a mask without tools", c.group)
		}
	}
}
