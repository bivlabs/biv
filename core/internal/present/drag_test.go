package present

import (
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func TestComputerDragRow(t *testing.T) {
	for _, tc := range []struct {
		args, output string
		failed       bool
		key          phrase
	}{
		{`{"app":"example.notes","action":"drag","x":3,"y":4,"to_x":40,"to_y":50}`, `{"applied":true}`, false, screenDragged},
		{`{"app":"example.notes","action":"click","x":3,"y":4}`, `{"applied":true}`, false, screenUsed},
		{`{"app":"example.notes","action":"drag","x":3,"y":4,"to_x":40,"to_y":50}`, "\nTool error: " + desktop.ErrDragUnsupported.Error(), true, dragUnavailable},
	} {
		start := state(core.Running)
		start.Run.Request.Loop.Version = 1
		call := provider.ToolCall{ID: "act", Name: "computer_act", Arguments: []byte(tc.args)}
		events := journal(start, core.Event{Kind: "tool_started", ToolCall: &call},
			core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: call.ID, IsError: tc.failed, Content: tc.output}})
		for lang, words := range map[Lang]*phrases{English: &en, Korean: &ko} {
			turn, _ := checked(t, lang, events)
			var item *protocol.Item
			for i := range turn.Items {
				if turn.Items[i].Detail.Tool == "computer_act" {
					item = &turn.Items[i]
				}
			}
			if item == nil || item.Display.Done != words[tc.key].Done || (tc.failed != (item.State == protocol.ItemFailed)) ||
				!tc.failed && item.Display.Title != words[tc.key].Title {
				t.Fatal(lang, tc.args, item)
			}
		}
	}
}
