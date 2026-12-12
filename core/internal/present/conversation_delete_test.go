package present

import (
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/protocol"
)

func TestConversationDeleteApprovalCard(t *testing.T) {
	for _, tc := range []struct{ summary, line string }{
		{`Delete the conversation "Shop page" for good`, `"Shop page"`},
		{"Delete a saved conversation for good", ""},
	} {
		r := core.ApprovalRequest{ID: "delete", SHA256: strings.Repeat("ab", 32), Workspace: "/work",
			ToolCall: provider.ToolCall{ID: "delete", Name: "remove_conversation", Arguments: []byte(`{}`)},
			Danger:   &tools.Danger{Action: tools.Action{Class: tools.ConversationDelete, Summary: tc.summary}}}
		_, a := checked(t, English, journal(state(core.Running), core.Event{Kind: "approval_requested", Approval: &r}))
		if len(a) != 1 || a[0].Display.Title != en[conversationDelete].Title || a[0].Display.Summary != tc.line || a[0].Effect != protocol.EffectIrreversible {
			t.Errorf("%q: %+v", tc.summary, a)
		}
	}
	if en[conversationDelete].Title == "" || ko[conversationDelete].Title == "" || ko[conversationDelete].Next == "" {
		t.Fatal("a language has no words for the card")
	}
}
