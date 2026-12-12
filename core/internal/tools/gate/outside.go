package gate

import (
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

type outsideRefusal struct {
	kind   string
	action tools.Action
}

func (r *outsideRefusal) Error() string { return r.kind }
func (r *outsideRefusal) Unwrap() error { return tools.ErrPermission }

func outsideBoundary(call string, a tools.Assessment) error {
	for _, effect := range a.Actions {
		if (call == "process_start" || call == "process_input") && protectedClass(effect.Class) {
			return &outsideRefusal{"foreground_required", tools.Action{Class: effect.Class, Targets: []tools.ActionTarget{{Kind: "required_tool", Value: "run_command"}}}}
		}
		if effect.Class != "browser_irreversible" && effect.Class != "computer_irreversible" {
			continue
		}
		var account, payment bool
		for _, t := range effect.Targets {
			switch t.Kind {
			case "url":
				account = account || provider.SubscriptionAccountOrigin(t.Value)
			case "label", "control", "form":
				payment = payment || tools.PaymentControl(t.Value)
			}
		}
		if account && payment {
			return tools.ErrSubscriptionPurchase
		}
	}
	return nil
}
