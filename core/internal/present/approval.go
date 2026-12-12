package present

import (
	"strconv"
	"strings"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/protocol"
)

func approvalEffect(r *core.ApprovalRequest) protocol.Effect {
	if d := r.Danger; d != nil {
		if d.Sends {
			return protocol.EffectOutbound
		}
		switch d.Class {
		case "git_push", "publish", "deploy", "remote_write":
			return protocol.EffectOutbound
		case "discard_changes", "delete_recursive", "delete_outside", "overwrite_outside", "conversation_delete":
			return protocol.EffectIrreversible
		case "protected_file_replace", "protected_file_batch", "browser_irreversible", "computer_irreversible",
			"permissions_outside", "shell_startup", "credential_access", "scheduled_job":
			if core.IsProtectedApproval(r.ID) {
				return protocol.EffectIrreversible
			}
		}
	}
	return protocol.EffectUnknown
}

func (w *phrases) batchDisclosure(r *core.ApprovalRequest) (title, summary string) {
	targets := r.Danger.Targets
	var lines []string
	for i := 0; i+1 < len(targets); i += 2 {
		from, to := targets[i], targets[i+1]
		dest := strconv.Quote(to.Value)
		if to.Kind == "trash" {
			dest = w[trashDestination].Title
		}
		lines = append(lines, strconv.Quote(from.Value)+" → "+dest)
	}
	return w[moveBatch].Title, strings.Join(lines, "\n")
}

func (w *phrases) spendLimitDisplay(r *core.ApprovalRequest) (protocol.Display, string) {
	values := map[string]string{}
	for _, t := range r.Danger.Targets {
		values[t.Kind] = t.Value
	}
	d, line := w[spendClear], strconv.Quote(values["service"])+" "+values["limit_from"]
	if to, ok := values["limit_to"]; ok {
		d, line = w[spendRaise], line+" → "+to
	}
	d.Summary = line
	return d, line
}

func conversationDeleteTitle(summary string) string {
	start, end := strings.Index(summary, `"`), strings.LastIndex(summary, `"`)
	if start < 0 || end <= start {
		return ""
	}
	return summary[start : end+1]
}

func (p *Run) approvalRequested(e core.Event) {
	r := e.Approval
	if r == nil {
		return
	}
	effect := approvalEffect(r)
	d := p.words[permission]
	switch effect {
	case protocol.EffectOutbound:
		d = p.words[outbound]
	case protocol.EffectIrreversible:
		d = p.words[irreversible]
	}
	detail := callDetail(r.ToolCall)
	var disclosure string
	if core.IsProtectedApproval(r.ID) && r.Danger != nil && r.Danger.Class == "protected_file_batch" {
		d.Title, disclosure = p.words.batchDisclosure(r)
		d.Doing, d.Summary = "", disclosure
	}
	if core.IsProtectedApproval(r.ID) && r.Danger != nil && r.Danger.Class == "protected_file_replace" && len(r.Danger.Targets) != 0 {
		disclosure = strconv.Quote(r.Danger.Targets[0].Value)
		d.Title, d.Doing, d.Summary = p.words[replaceFile].Title, "", disclosure
	}
	if r.Danger != nil && r.Danger.Class == "spend_limit_raise" {
		d, disclosure = p.words.spendLimitDisplay(r)
	}
	if r.Danger != nil && r.Danger.Class == "conversation_delete" {
		d, disclosure = p.words[conversationDelete], conversationDeleteTitle(r.Danger.Summary)
		d.Summary = disclosure
	}
	if r.Danger != nil && r.Danger.Class == "pictures_send" {
		d = p.words[picturesSendAsk]
	}
	if n := e.Computer; p.loop != nil && n != nil && n.Event == "action_waiting" {
		detail.Computer = n
		d = p.words.computerApproval(n)
		effect = protocol.EffectIrreversible
	}
	item := p.start(e.Sequence, protocol.Item{
		Kind: protocol.ItemApproval, State: protocol.ItemRunning, Text: disclosure, Display: d, Detail: detail,
	})
	p.pending[r.ID] = gateIndex{gate: len(p.approvals), item: item}
	a := protocol.Approval{
		ID: r.ID, Turn: p.turn.ID, Item: p.turn.Items[item].ID, Revision: e.Sequence, SHA256: r.SHA256, Effect: effect, Display: d,
	}
	p.approvals = append(p.approvals, a)
	p.changes = append(p.changes, Change{Kind: ApprovalRequested, Approval: &a})
	p.active()
}

func (p *Run) approvalDecided(e core.Event) {
	d := e.ApprovalDecision
	if d == nil {
		return
	}
	i, ok := p.pending[d.ApprovalID]
	if !ok || p.approvals[i.gate].Revision != d.RequestedSequence || p.approvals[i.gate].SHA256 != d.SHA256 {
		return
	}
	switch decision := protocol.Decision(d.Decision); decision {
	case protocol.DecisionExpired:
		if !core.IsProtectedApproval(d.ApprovalID) {
			return
		}
		fallthrough
	case protocol.DecisionApprove, protocol.DecisionDeny:
		p.resolve(i, decision)
		p.active()
	}
}

func (p *Run) resolve(i gateIndex, decision protocol.Decision) {
	a := &p.approvals[i.gate]
	delete(p.pending, a.ID)
	a.Decision = &decision
	a.Display.Doing = ""
	switch decision {
	case protocol.DecisionApprove:
		a.Display.Done = p.words[approved].Done
	case protocol.DecisionDeny:
		a.Display.Done = p.words[denied].Done
	case protocol.DecisionExpired:
		a.Display.Done = p.words[expired].Done
	}
	p.changes = append(p.changes, Change{Kind: ApprovalResolved, Approval: new(*a)})
	p.turn.Items[i.item].Display = a.Display
	p.finish(i.item, protocol.ItemCompleted)
}
