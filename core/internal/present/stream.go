package present

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present/plainwords"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

type textStream struct {
	index int
	text  strings.Builder
	open  bool
}

func (p *Run) appendText(e core.Event, stream *textStream, item protocol.Item) {
	if e.Text == "" {
		return
	}
	first := !stream.open
	stream.text.WriteString(e.Text)
	if first {
		stream.open = true
		item.Text = e.Text
		stream.index = p.start(e.Sequence, item)
		return
	}
	p.turn.Items[stream.index].Text = stream.text.String()
	p.delta(stream.index, e.Text, "")
}

func (p *Run) textDelta(e core.Event) {
	if p.loop != nil {
		return
	}
	p.endThought()
	p.appendText(e, &p.replyText, protocol.Item{Kind: protocol.ItemMessage, Role: protocol.RoleBiv, Display: p.words[reply]})
}

func (p *Run) thinkingDelta(e core.Event) {
	p.appendText(e, &p.thought, protocol.Item{Kind: protocol.ItemThinking, Display: p.words[thinking]})
}

func (p *Run) endThought() {
	if p.thought.open {
		p.finish(p.thought.index, protocol.ItemCompleted)
		p.thought.text.Reset()
		p.thought.open = false
	}
}

func attached(m *provider.Message) *protocol.ItemDetail {
	if len(m.Images) == 0 {
		return nil
	}
	d := &protocol.ItemDetail{}
	for _, picture := range m.Images {
		d.Blobs = append(d.Blobs, protocol.BlobRef("blob:"+picture.ID))
	}
	return d
}

func (p *Run) message(e core.Event) {
	m := e.Message
	if m == nil {
		return
	}
	item := protocol.Item{Kind: protocol.ItemMessage}
	switch m.Role {
	case provider.ToolRole:
		p.toolResult(m)
		return
	case provider.User:
		if p.loop != nil && e.PlanReading != nil {
			p.loop.startPlan = e.PlanReading
		}
		item.Role, item.Display, item.Detail = protocol.RoleUser, p.words[userMessage], attached(m)
	case provider.Assistant:
		p.endThought()
		final := p.loop != nil && len(m.ToolCalls) == 0
		if p.loop != nil && m.Content != "" {
			if p.loop.held {
				p.endHeld(p.loop.folded)
			}
			if final && (p.researching || p.wordsPolicy.AboutPersistence(m.Content)) {
				item.Role, item.Display = protocol.RoleBiv, p.words[reply]
				p.holdReply(p.start(e.Sequence, item))
				p.pendingReply = &e
				return
			}
			msg := *m
			msg.Content = p.releaseReply(e, m.Content, plainwords.Unknown())
			m = &msg
		}
		if p.replyText.open {
			i := p.replyText.index
			p.replyText.text.Reset()
			p.replyText.open = false
			p.turn.Items[i].Text = m.Content
			if final {
				p.holdReply(i)
				return
			}
			p.finish(i, protocol.ItemCompleted)
			return
		}
		if m.Content == "" {
			return
		}
		item.Role, item.Display = protocol.RoleBiv, p.words[reply]
		if final {
			item.Text = m.Content
			p.holdReply(p.start(e.Sequence, item))
			return
		}
	default:
		return
	}
	i := p.start(e.Sequence, item)
	p.turn.Items[i].Text = m.Content
	p.finish(i, protocol.ItemCompleted)
}

func (p *Run) releaseReply(e core.Event, text string, facts plainwords.Facts, labels ...[2]int) string {
	policy := p.wordsPolicy
	policy.Labels = labels
	var phrases map[string]string
	if notes := e.ReplyWords; notes != nil {
		policy.Person = maps.Clone(notes.Known)
		if policy.Person == nil {
			policy.Person = make(plainwords.Vocabulary)
		}
		maps.Copy(policy.Person, p.wordsPolicy.Person)
		phrases = notes.Phrases
	}
	return policy.Release(text, phrases, facts)
}

func (p *Run) checkedVerdict(e core.Event) {
	if p.pendingReply != nil && e.CompletionVerdict != nil {
		v := *e.CompletionVerdict
		facts := p.replyFacts(e)
		m := p.pendingReply
		item := &p.turn.Items[p.loop.heldItem]
		text, labels := p.annotatedReply(e, m.Message.Content)
		item.Text = p.releaseReply(*m, text, facts, labels...)
		p.pendingReply = nil
		v.Sources = nil
		e.CompletionVerdict = &v
	}
	p.verdict(e)
}

func (p *Run) replyFacts(e core.Event) plainwords.Facts {
	facts := plainwords.Unknown()
	for _, c := range e.CompletionVerdict.Checks {
		target, ok := p.pageChecks[c.ID]
		if !ok || c.ID == "" || target != c.Target || c.Digest == "" || c.Outcome != "pass" || c.Sequence <= c.LastWrite || e.Sequence < c.Sequence {
			continue
		}
		if facts.Reopen.Source != "" {
			return plainwords.Unknown()
		}
		facts.Reopen = plainwords.Observed{Value: "retained", Source: c.ID}
		if obs := c.Persistence; obs != nil && obs.SourceID != "" {
			if obs.Storage == "browser" {
				facts.Storage = plainwords.Observed{Value: obs.Storage, Source: obs.SourceID}
			}
			if obs.Loss == "clear_site_data" {
				facts.Loss = plainwords.Observed{Value: obs.Loss, Source: obs.SourceID}
			}
		}
	}
	return facts
}

func (p *Run) holdReply(i int) {
	l := p.loop
	if l.held {
		p.endHeld(l.folded)
	}
	l.held, l.heldItem, l.folded = true, i, false
}

func (p *Run) foldReply() {
	l := p.loop
	if !l.held || l.folded {
		return
	}
	l.folded = true
	item := &p.turn.Items[l.heldItem]
	item.Superseded, item.Display = true, p.words[replyFolded]
	p.itemChange(ItemUpdated, *item)
}

func (p *Run) endHeld(replaced bool) {
	l := p.loop
	if l == nil || !l.held {
		return
	}
	if m := p.pendingReply; m != nil {
		p.turn.Items[l.heldItem].Text = p.releaseReply(*m, m.Message.Content, plainwords.Unknown())
		p.pendingReply = nil
	}
	if !replaced {
		item := &p.turn.Items[l.heldItem]
		item.Superseded, item.Display = false, p.words[reply]
	}
	l.held, l.folded = false, false
	p.finish(l.heldItem, protocol.ItemCompleted)
}

type preview struct {
	index  int
	detail *protocol.ItemDetail
	shown  time.Time
}

func (p *Run) toolPreview(e core.Event) {
	v := e.ToolPreview
	if v == nil {
		return
	}
	p.endThought()
	if p.loop != nil {
		p.writePreview(e)
		return
	}
	pr, found := p.previews[v.CallID]
	pr.detail = callDetail(provider.ToolCall{Name: v.Name, Arguments: v.Arguments})
	if !found {
		pr.index = p.start(e.Sequence, protocol.Item{Kind: protocol.ItemNotice, Detail: pr.detail, Display: p.words[preparing]})
	}
	p.previews[v.CallID] = pr
	if v.Complete {
		p.endPreview(v.CallID)
	}
}

func (p *Run) endPreview(id string) {
	if pr, ok := p.previews[id]; ok {
		p.turn.Items[pr.index].Detail = pr.detail
		p.finish(pr.index, protocol.ItemCompleted)
		delete(p.previews, id)
	}
}

func (p *Run) endStreams() {
	p.endThought()
	if p.replyText.open {
		i := p.replyText.index
		p.turn.Items[i].Display = p.words[partialReply]
		p.finish(i, protocol.ItemCompleted)
		p.replyText.text.Reset()
		p.replyText.open = false
	}
	if l := p.loop; l != nil && l.held && !l.folded {
		p.endHeld(false)
	}
	for _, id := range slices.SortedFunc(maps.Keys(p.previews), func(a, b string) int {
		return cmp.Compare(p.previews[a].index, p.previews[b].index)
	}) {
		p.endPreview(id)
	}
}

func (p *Run) modelRequest(e core.Event) {
	if e.ModelRequest != nil {
		p.endStreams()
		clear(p.tools)
		if p.loop != nil {
			p.thought.index = p.start(e.Sequence, protocol.Item{Kind: protocol.ItemThinking, Display: p.words[thinking]})
			p.thought.open = true
		}
	}
}

func (p *Run) annotatedReply(e core.Event, original string) (string, [][2]int) {
	v := e.CompletionVerdict
	answer := []rune(original)
	var reply strings.Builder
	var labels [][2]int
	label := func(text string) {
		start := reply.Len()
		reply.WriteString(text)
		labels = append(labels, [2]int{start, reply.Len()})
	}
	at := 0
	for _, claim := range v.Sources {
		end := claim.Answer.End
		start := end - len([]rune(claim.Reference))
		if claim.Annotation {
			if end == 0 {
				continue
			}
			start = end
		}
		if start < at || end > len(answer) || !claim.Annotation && string(answer[start:end]) != claim.Reference {
			continue
		}
		if !claim.Annotation && claim.Read == nil && start >= at+2 && string(answer[start-2:start]) == "](" && end < len(answer) && answer[end] == ')' {
			start--
			end++
		}
		if !claim.Annotation && claim.Read != nil {
			start = end
			if end < len(answer) && answer[end] == ')' {
				start++
				end++
			}
		}
		reply.WriteString(string(answer[at:start]))
		at = end
		if claim.Read == nil {
			if start > 0 && (answer[start-1] == ']' || claim.Annotation) {
				reply.WriteByte(' ')
			}
			label(p.words[sourceUnverified].Title)
			continue
		}
		label(" — " + p.sourceLabel(claim.Read.Title, claim.Read.Date, claim.Read.URL))
	}
	reply.WriteString(string(answer[at:]))
	return reply.String(), labels
}

func (p *Run) researchNotice(e core.Event) {
	if e.CompletionVerdict != nil {
		if p.loop.held {
			item := &p.turn.Items[p.loop.heldItem]
			item.Text, _ = p.annotatedReply(e, item.Text)
		}
		return
	}
	d := p.words[lookedUp]
	detail := &protocol.ItemDetail{Notice: &protocol.NoticeDetail{Kind: "sources"}}
	if e.Kind == "research_waiver" {
		detail.Notice.Kind = "research_waiver"
	}
	switch e.ResearchWaiver {
	case "near_limit":
		d = p.words[nearLimit]
	case "no_research_tool":
		d = p.words[lookupUnavailable]
	case "failed_research":
		d = p.words[lookupFailed]
	case "fresh_lessons":
		d = p.words[lookupRecalled]
	}
	text := d.Done
	if e.Kind == "question_recalled" {
		detail = nil
		d = p.words[rememberedChoice]
		text = d.Title
	}
	if s := e.ResearchSummary; s != nil && s.Count > 0 {
		hosts := strings.Join(s.Hosts, ", ")
		if s.Count == 1 {
			text = p.words[sourceOne].Title
		} else {
			text = strings.Replace(p.words[sourceMany].Title, "#", strconv.Itoa(s.Count), 1)
		}
		if hosts != "" {
			text += ": " + hosts
		}
		if l := p.loop; l != nil {
			for _, url := range l.checks.Sources {
				if line, ok := l.sourceLines[url]; ok {
					text += "\n" + line
				}
			}
			for _, row := range l.departureRows {
				text += "\n" + row
			}
		}
	}
	if l := p.loop; l != nil && l.sourceOpen && (e.Kind == "research_read" || e.Kind == "research_notice") {
		item := &p.turn.Items[l.sourceIndex]
		item.Text = text
		if e.Kind == "research_notice" {
			p.finish(l.sourceIndex, protocol.ItemCompleted)
			l.sourceOpen = false
		} else {
			p.itemChange(ItemUpdated, *item)
		}
		return
	}
	i := p.start(e.Sequence, protocol.Item{Kind: protocol.ItemNotice, Text: text, Display: d, Detail: detail})
	if e.Kind == "research_read" {
		p.loop.sourceOpen, p.loop.sourceIndex = true, i
		return
	}
	p.finish(i, protocol.ItemCompleted)
}

func (p *Run) sourceLabel(title, date, url string) string {
	if title == "" {
		title = url
	}
	if date == "" {
		date = p.words[sourceUndated].Title
	}
	return title + " (" + date + ")"
}
