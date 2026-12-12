package present

import "github.com/bivlabs/biv/core/protocol"

type ChangeKind string

const (
	TurnStarted       ChangeKind = "turn/started"
	TurnUpdated       ChangeKind = "turn/updated"
	TurnCompleted     ChangeKind = "turn/completed"
	ItemStarted       ChangeKind = "item/started"
	ItemUpdated       ChangeKind = "item/updated"
	ItemDelta         ChangeKind = "item/delta"
	ItemCompleted     ChangeKind = "item/completed"
	ApprovalRequested ChangeKind = "approval/requested"
	ApprovalResolved  ChangeKind = "approval/resolved"
	QuestionRequested ChangeKind = "question/requested"
	QuestionAnswered  ChangeKind = "question/answered"
)

type Change struct {
	Kind     ChangeKind
	Turn     *protocol.Turn
	Item     *protocol.Item
	Delta    *protocol.ItemDelta
	Approval *protocol.Approval
	Question *protocol.Question
}

func (p *Run) turnChange(kind ChangeKind) {
	t := p.turn
	t.Items = nil
	p.changes = append(p.changes, Change{Kind: kind, Turn: &t})
}

func (p *Run) itemChange(kind ChangeKind, item protocol.Item) {
	if item.Detail != nil {
		item.Detail = new(*item.Detail)
	}
	p.changes = append(p.changes, Change{Kind: kind, Item: &item})
}

func (p *Run) delta(i int, text, output string) {
	p.changes = append(p.changes, Change{Kind: ItemDelta, Delta: &protocol.ItemDelta{
		Turn: p.turn.ID, Item: p.turn.Items[i].ID, Text: text, Output: output,
	}})
}
