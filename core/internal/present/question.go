package present

import (
	"slices"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/protocol"
)

func (p *Run) questionRequested(e core.Event) {
	r := e.Question
	if r == nil {
		return
	}
	spec := r.Spec
	d := protocol.Display{Title: spec.Title, Doing: spec.Prompt}
	var detail *protocol.ItemDetail
	if n := e.Computer; p.loop != nil && n != nil {
		spec, d = p.words.computerQuestion(spec, n)
		detail = &protocol.ItemDetail{Computer: n}
	}
	if n := e.Extension; p.loop != nil && n != nil && n.Event == "trust_asked" {
		if trust := p.words.trustDisplay(*n); trust.Title != "" {
			spec = p.words.trustSpecFrom(trust)
			d = trust
			if CheckDisplay(d) != nil {
				redacted := *n
				redacted.Name, redacted.Host = "…", "…"
				d = p.words.trustDisplay(redacted)
			}
		}
	}
	if p.loop != nil && r.Purpose == core.BriefCheck {
		spec, d = briefCheckQuestion(p, spec)
	}
	if CheckDisplay(d) != nil {
		if detail != nil {
			d.Doing = ""
		} else {
			d = p.words[waitingAnswer]
		}
	}
	if r.Private != nil {
		d = protocol.Display{Title: p.words[privateKeyAsked].Title, Doing: d.Doing}
	}

	i := p.start(e.Sequence, protocol.Item{Kind: protocol.ItemQuestion, Display: d, Detail: detail, Text: spec.Title + "\n" + spec.Prompt})
	q := protocol.Question{ID: r.ID, Turn: p.turn.ID, Revision: e.Sequence, SHA256: r.SHA256,
		Display: d, Multiple: spec.MultiSelect, AllowText: true}
	if l := p.loop; l != nil {
		q.Required = r.Spec.Required
		if !l.wrote && e.Computer == nil && e.Extension == nil && l.askCall != "" && l.askCall == r.ToolCallID {
			l.interviews++
			q.Interview = l.interviews
		}
	}
	for _, o := range spec.Options {
		c := protocol.Choice{ID: o.ID, Label: o.Label}
		if p.loop != nil {
			c.Description = o.Description
		}
		q.Choices = append(q.Choices, c)
	}
	if r.Private != nil {
		q.Private = new(*r.Private)
	}
	p.asking[r.ID] = gateIndex{gate: len(p.questions), item: i}
	p.questions = append(p.questions, q)
	p.changes = append(p.changes, Change{Kind: QuestionRequested, Question: &q})
	p.active()
}

func (p *Run) questionAnswered(e core.Event) {
	a := e.Answer
	if a == nil {
		return
	}
	i, ok := p.asking[a.QuestionID]
	if !ok || p.questions[i.gate].Revision != a.RequestedSequence || p.questions[i.gate].SHA256 != a.SHA256 {
		return
	}
	p.resolveQuestion(i, a)
	p.active()
}

func (p *Run) resolveQuestion(i gateIndex, a *core.QuestionAnswer) {
	q := &p.questions[i.gate]
	delete(p.asking, q.ID)
	done := questionExpired
	if a == nil {
		q.Expired = true
	} else {
		q.Answer = &protocol.Answer{Choices: slices.Clone(a.Choices), Text: a.Text, Given: a.Given}
		if p.loop != nil && !(a.Skipped && q.Required) && q.Private == nil {
			item := &p.turn.Items[i.item]
			var d protocol.ItemDetail
			if item.Detail != nil {
				d = *item.Detail
			}
			answer := &protocol.AnswerDetail{Text: a.Text, LeftToBiv: a.Skipped}
			for _, c := range q.Choices {
				if slices.Contains(a.Choices, c.ID) {
					answer.Labels = append(answer.Labels, c.Label)
					answer.LeftToBiv = answer.LeftToBiv || slices.Contains(delegateLabels, c.Label)
				}
			}
			d.Answer, item.Detail = answer, &d
		}
		done = answered
		switch {
		case q.Private != nil && a.Given:
			done = privateKeyGiven
		case q.Private != nil:
			done = privateKeyDeclined
		case a.Skipped:
			done = skipped
		}
	}
	q.Display.Doing, q.Display.Next, q.Display.Done = "", "", p.words[done].Done
	p.changes = append(p.changes, Change{Kind: QuestionAnswered, Question: new(*q)})
	p.turn.Items[i.item].Display = q.Display
	p.finish(i.item, protocol.ItemCompleted)
}

var delegateLabels = []string{"Biv에게 맡기기", "Let Biv decide"}
