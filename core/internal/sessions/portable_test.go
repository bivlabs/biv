package sessions

import (
	"encoding/json"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestPortableMessagesKeepProviderOwnedStateOnlyForTheRouteThatProducedIt(t *testing.T) {
	native := &provider.NativeState{Provider: provider.OpenAI, Blocks: []json.RawMessage{json.RawMessage(`{}`)}}
	type route struct{ model, binding string }
	here := route{"here", "account"}
	elsewhere, otherAccount := here, here
	elsewhere.model, otherAccount.binding = "elsewhere", "other-account"
	messages := []provider.Message{
		{Role: provider.User, Content: "ask"},
		{Role: provider.Assistant, Native: native, ToolCalls: []provider.ToolCall{{ID: "call-1", Name: "read_file"}}},
		{Role: provider.ToolRole, ToolCallID: "call-1", Content: "result"},
		{Role: provider.Assistant, Native: native},
		{Role: provider.Assistant, Content: "answer", Native: native},
		{Role: provider.Assistant, Content: "again", Native: native},
	}
	routes := []route{elsewhere, elsewhere, elsewhere, elsewhere, here, otherAccount}
	portable, dropped, restored := PortableMessages(messages, func(i int) bool { return routes[i] == here })
	if dropped != 3 || restored != 1 || len(portable) != 5 || messages[1].Native == nil {
		t.Fatalf("dropped %d and restored %d of %d messages, or the source lost its state", dropped, restored, len(portable))
	}
	for _, message := range portable {
		if (message.Native != nil) != (message.Content == "answer") {
			t.Fatalf("provider-owned state is on the wrong messages: %+v", portable)
		}
	}
	if len(portable[1].ToolCalls) != 1 || portable[1].ToolCalls[0].ID != "call-1" ||
		portable[2].ToolCallID != "call-1" || portable[2].Content != "result" || portable[4].Content != "again" {
		t.Fatalf("a tool round or an answer was lost: %+v", portable)
	}
}
