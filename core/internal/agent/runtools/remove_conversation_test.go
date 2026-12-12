package runtools

import (
	"encoding/json"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestRemoveConversationOnlyDeletionNowIsDangerous(t *testing.T) {
	removal := ConversationRemoval{Title: func(string) string { return "Shop page" }}
	for _, tc := range []struct {
		args      string
		dangerous bool
	}{
		{`{"action":"delete_now","conversation":"c1"}`, true},
		{`{"action":"delete_now","words":"shop page"}`, false},
		{`{"action":"remove","conversation":"c1"}`, false},
		{`{"action":"restore","words":"shop page"}`, false},
		{`{"action":"find","words":"shop page"}`, false},
		{`{"action":"delete_now","words":"a","conversation":"c1"}`, false},
	} {
		actions := RemoveConversationActions(removal, provider.ToolCall{Name: "remove_conversation", Arguments: json.RawMessage(tc.args)})
		danger := tools.Assessment{Actions: actions}.Danger()
		if (danger != nil) != tc.dangerous {
			t.Fatalf("%s: danger %+v", tc.args, danger)
		}
		if danger != nil && (danger.Class != tools.ConversationDelete || len(danger.Targets) != 1 || danger.Targets[0].Value != "c1") {
			t.Fatalf("%s: danger %+v", tc.args, danger)
		}
	}
}

func TestRemoveConversationLeaveActionsNameNoConversation(t *testing.T) {
	for _, tc := range []struct {
		args string
		ok   bool
	}{
		{`{"action":"remove_on_leave"}`, true},
		{`{"action":"keep_on_leave"}`, true},
		{`{"action":"remove_on_leave","words":"shop page"}`, false},
		{`{"action":"keep_on_leave","conversation":"c1"}`, false},
		{`{"action":"remove"}`, false},
		{`{"action":"remove","words":"shop page"}`, true},
	} {
		_, err := parseRemoveConversation(provider.ToolCall{Name: "remove_conversation", Arguments: json.RawMessage(tc.args)})
		if (err == nil) != tc.ok {
			t.Fatalf("%s: %v", tc.args, err)
		}
		if RemoveConversationActions(ConversationRemoval{Title: func(string) string { return "" }}, provider.ToolCall{Name: "remove_conversation", Arguments: json.RawMessage(tc.args)}) != nil && tc.ok {
			t.Fatalf("%s: assessed as a deletion", tc.args)
		}
	}
}
