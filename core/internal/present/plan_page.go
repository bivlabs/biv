package present

import (
	"encoding/json"
	"strings"

	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func (r *Run) planPage(seq uint64, call provider.ToolCall) bool {
	if call.Name != "show_plan_page" {
		return false
	}
	var args struct {
		Provider provider.Name `json:"provider"`
	}
	if json.Unmarshal(call.Arguments, &args) != nil || provider.PlanPage(args.Provider) == "" {
		return true
	}
	address := provider.PlanPage(args.Provider)
	d := r.words[planPageShown]
	d.Done = strings.NewReplacer("#1", subscriptionName(args.Provider), "#2", address).Replace(d.Done)
	page := &p.PlanPageNotice{Provider: string(args.Provider), Address: address}
	r.finish(r.start(seq, p.Item{Kind: p.ItemNotice, Display: d, Detail: &p.ItemDetail{PlanPage: page}}), p.ItemCompleted)
	return true
}
