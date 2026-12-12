package screen

import (
	"testing"

	"github.com/bivlabs/biv/core/internal/tools"
)

func TestApprovalDescribesOnlyTheObservedControl(t *testing.T) {
	for _, tc := range []struct{ class, kind, label, action string }{
		{"computer_irreversible", "label", "보내기", "send"}, {"browser_irreversible", "form", "Submit payment", "pay"},
		{"computer_irreversible", "label", "영구 삭제", "delete"}, {"browser_irreversible", "control", "button Post", "send"},
		{"browser_irreversible", "url", "https://delete.test", ""}, {"computer_irreversible", "identifier", "payment", ""},
	} {
		d := &tools.Danger{Action: tools.Action{Class: tc.class, Targets: []tools.ActionTarget{{Kind: tc.kind, Value: tc.label}}}}
		n := Approval(d)
		if n == nil || n.Outcome != tc.action {
			t.Errorf("%+v: %+v", tc, n)
		}
	}
	if Approval(nil) != nil || Approval(&tools.Danger{Action: tools.Action{Class: "mcp_destructive"}}) != nil {
		t.Fatal("unrelated approval received computer metadata")
	}
}
