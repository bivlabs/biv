package present

import (
	"slices"
	"strings"
	"unicode"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/protocol"
)

type loopView struct {
	verified    *protocol.Item
	askCall     string
	interviews  int
	sizes       map[string]int64
	hasPlan     bool
	index       int
	sourceOpen  bool
	sourceIndex int
	sourceLines map[string]string
	finishNames map[string]string
	plan        protocol.PlanDetail
	worked      uint8
	rechecking  bool
	wrote       bool
	checked     bool
	tried       bool
	open        string
	held        bool
	heldItem    int
	folded      bool
	page        core.RenderedPage
	checks      protocol.EvidenceDetail
	startPlan   *core.PlanReading
	parts       map[core.RunID]int
	partLines   map[core.RunID]string

	browserSize               string
	browserSeen, browserAgain bool

	briefCheckLater, briefCheckDecided []string
	briefWays                          briefCheckWays
	briefWayNames                      map[string]string

	departureRows []string
}

func (p *Run) planChange(e core.Event) {
	l := p.loop
	if l == nil || l.rechecking {
		return
	}
	switch {
	case e.Kind == "brief" && e.Brief != nil:
		l.plan.Page = e.Brief.PlanPage
		l.plan.Goal, l.plan.ForWhom, l.plan.DoneWhen = e.Brief.Goal, e.Brief.ForWhom, e.Brief.DoneWhen
		l.briefCheckLater, l.briefCheckDecided = e.Brief.Later, e.Brief.Assumptions
		l.briefWays, l.briefWayNames = briefCheckWays{}, map[string]string{}
		if a := e.Brief.Alternatives; a != nil {
			l.briefWays = briefCheckWays{why: a.Why, person: a.PickedByPerson(), trial: a.Trial}
			for _, o := range a.Options {
				l.briefWays.add(o.ID == a.Recommended, o.Approach, o.TradeOff)
				l.briefWayNames[o.ID] = o.Approach
			}
		}
		departureChange(p, e)
		l.finishNames = nil
		if len(e.Brief.FinishIDs) == len(e.Brief.DoneWhen) {
			l.finishNames = map[string]string{}
			for i, id := range e.Brief.FinishIDs {
				l.finishNames[id] = e.Brief.DoneWhen[i]
			}
		}
	case e.Kind == "todo":
		l.plan.Steps = nil
		for _, t := range e.Todo {
			l.plan.Steps = append(l.plan.Steps, protocol.PlanStep{ID: t.ID, Title: t.Title, Status: string(t.Status)})
		}
	default:
		return
	}
	if !l.hasPlan && l.plan.Page == "" && len(l.plan.Steps) == 0 && l.plan.Goal == "" {
		return
	}
	lines := []string{}
	if l.plan.Goal != "" {
		lines = append(lines, l.plan.Goal)
	}
	lines = append(lines, l.plan.DoneWhen...)
	if w := l.briefWays; w.taken != "" {
		lines = append(lines, p.words[w.label()].Title+": "+w.taken)
	}
	if l.plan.Page != "" {
		lines = append(lines, l.plan.Page)
	}
	for _, s := range l.plan.Steps {
		label := map[string]phrase{"pending": planPending, "doing": planDoing, "done": planDone, "dropped": planDropped}[s.Status]
		lines = append(lines, p.words[label].Title+": "+s.Title)
	}
	detail := &protocol.ItemDetail{Plan: new(l.plan)}
	text := strings.Join(lines, "\n")
	if !l.hasPlan {
		l.hasPlan = true
		l.index = p.start(e.Sequence, protocol.Item{Kind: protocol.ItemPlan, Detail: detail, Text: text, Display: p.words[planTitle]})
		return
	}
	item := &p.turn.Items[l.index]
	item.Detail, item.Text = detail, text
	p.itemChange(ItemUpdated, *item)
}

func helperSharedSource(p *Run, e core.Event) {
	e.Kind = "research_read"
	p.loopObservation(e)
}

func (p *Run) loopObservation(e core.Event) {
	l := p.loop
	if l == nil {
		return
	}
	if f := e.File; f != nil && f.Outcome == "unknown" {
		delete(l.sizes, f.Path)
	}
	if l.page.Observe(e) {
		l.checks.Rendered, l.checked = true, true
		if b := e.BrowserAction; b != nil && b.Screenshot != nil && b.Screenshot.Image.ID != "" {
			l.checks.Screenshots = append(l.checks.Screenshots, b.Screenshot.Image.ID)
		}
	}
	if f := e.File; e.Kind == "file_write_finished" && f != nil {
		if f.Outcome == "applied" {
			if f.After == nil {
				delete(l.sizes, f.Path)
			} else {
				if l.sizes == nil {
					l.sizes = make(map[string]int64)
				}
				l.sizes[f.Path] = f.After.Size
			}
		}
		if call := p.tools[f.ToolCallID]; call != nil {
			if p.Preview != nil {
				call.receipt = e
			}
			call.rewrote = f.Before != nil
			if f.After != nil {
				call.size = f.After.Size
			}
		}
	}
	if b := e.BrowserAction; e.Kind == "browser_action" && b != nil {
		if call := p.tools[b.ToolCallID]; call != nil {
			call.receipt = e
		}
	}
	switch {
	case e.Kind == "file_write_finished" && e.File != nil && e.File.Outcome == "applied" && e.File.Path != "",
		e.Kind == "turn_undo" && e.TurnUndo != nil && e.TurnUndo.Commit != "":
		l.browserAgain = l.browserSeen
		if e.TurnUndo != nil {
			for _, name := range e.TurnUndo.Files {
				delete(l.sizes, name)
			}
		}
		l.checks.Commands, l.checks.Rendered, l.checks.Screenshots, l.tried = nil, false, nil, false
	case e.Kind == "research_read" && e.ResearchRead != nil && e.ResearchRead.Error == "":
		for _, address := range e.ResearchRead.URLs {
			if core.ResearchHost(address) != "" && !slices.Contains(l.checks.Sources, address) {
				l.checks.Sources = append(l.checks.Sources, address)
			}
			if s := e.ResearchSummary; s != nil && s.Publication != nil {
				if l.sourceLines == nil {
					l.sourceLines = make(map[string]string)
				}
				line := p.sourceLabel(s.Publication.Title, s.Publication.Date, address)
				if s.Publication.Title != "" {
					line += " — " + address
				}
				l.sourceLines[address] = line
			}
		}
		e.ResearchSummary = departureSourceSummary(l)
		p.researchNotice(e)
	}
}

func (p *Run) recordCheck(command string, code *int, confirmed, failed bool) {
	result := "unconfirmed"
	if failed {
		result = "failed"
	} else if confirmed && code != nil && *code == 0 {
		result = "passed"
	}
	p.loop.checked = true
	p.loop.checks.Commands = append(p.loop.checks.Commands, protocol.CommandCheck{Command: command, ExitCode: code, Result: result})
}

func (p *Run) verdict(e core.Event) {
	v := e.CompletionVerdict
	if p.loop == nil || v == nil {
		return
	}
	p.loop.verified = nil
	facts := ReduceVerdict(e)
	if facts.Repair {
		p.foldReply()
	} else {
		if len(v.Sources) != 0 {
			p.researchNotice(e)
		}
		p.endHeld(false)
	}
	d := p.loop.checks
	d.Repair = facts.Repair
	title := checksTitle
	var lines []string
	for _, check := range facts.Checks {
		label, mark := checkUnknown, "unchecked"
		switch check.Status {
		case protocol.CheckPassed:
			label, mark = checkPassed, "checked"
		case protocol.CheckFailed:
			label, mark = checkFailed, "failed"
		}
		name := p.loop.finishNames[check.ID]
		if name == "" {
			name = check.Target
		} else if check.Target != "" {
			name += " (" + check.Target + ")"
		}
		text := p.words[label].Title
		if name != "" {
			text += ": " + name
		}
		lines = append(lines, text)
		d.Lines = append(d.Lines, protocol.EvidenceLine{Text: evidenceText(text), Mark: mark})
	}
	for _, cmd := range d.Commands {
		label, mark := checkUnknown, "unchecked"
		switch cmd.Result {
		case "passed":
			label, mark = checkPassed, "checked"
		case "failed":
			label, mark = checkFailed, "failed"
		}
		lines = append(lines, p.words[label].Title+": "+cmd.Command)
		text := p.words[label].Title
		if name, _, _ := strings.Cut(cmd.Command, " "); name != "" && !strings.HasPrefix(name, `"`) {
			text += ": " + name
		}
		d.Lines = append(d.Lines, protocol.EvidenceLine{Text: evidenceText(text), Mark: mark})
	}
	for _, name := range v.KeyboardPassed {
		text := p.words[keyboardPassed].Title + ": " + name
		lines = append(lines, text)
		d.Lines = append(d.Lines, protocol.EvidenceLine{Text: evidenceText(text), Mark: "checked"})
	}
	if d.Rendered && len(v.Checks) == 0 {
		lines = append(lines, p.words[checkedPage].Title)
		d.Lines = append(d.Lines, protocol.EvidenceLine{Text: p.words[checkedPage].Title, Mark: "checked"})
	}
	if len(lines) == 0 {
		k := noChecks
		if p.loop.tried {
			k = triedOwn
		}
		none := prose(p.words[k].Title, p.words[k].Next)
		lines = append(lines, none)
		if len(v.Gaps) == 0 {
			d.Lines = append(d.Lines, protocol.EvidenceLine{Text: none, Mark: "unchecked"})
		}
	}
	for _, gap := range v.Gaps {
		if !strings.HasPrefix(gap.Code, "keyboard_") && !strings.HasPrefix(gap.Code, "sweep_") {
			d.Gaps = append(d.Gaps, protocol.EvidenceGap{Code: gap.Code, Detail: gap.Detail})
		}
		if gap.Code == "artifact_fail" || gap.Code == "artifact_unchecked" {
			continue
		}
		claim := p.words[unconfirmedClaim]
		reason := prose(claim.Title, claim.Next)
		broke := gap.Code == "audit_finding" && slices.Contains(v.RenameBroken, gap.Detail)
		switch gap.Code {
		case "audit_finding":
			if broke {
				reason = p.words[renameBroke].Title + ": " + gap.Detail
			}
		case "open_todo":
			name := gap.Detail
			for _, step := range p.loop.plan.Steps {
				if step.ID == name {
					name = step.Title
					break
				}
			}
			reason = p.words[openStep].Title + ": " + name
		case "missing_check":
			reason = p.words[missingCheck].Title
		case "missing_rendered_look":
			reason = p.words[missingLook].Title + ": " + gap.Detail
		case "keyboard_fail":
			reason = p.words[keyboardFailed].Title + ": " + gap.Detail
		case "keyboard_unchecked":
			reason = p.words[keyboardUntried].Title + ": " + gap.Detail
		case "sweep_fail":
			reason = p.words[sweepFound[gap.Detail]].Title
		case "sweep_unchecked":
			reason = p.words[sweepUntried].Title
		}
		lines = append(lines, reason)
		mark := "unchecked"
		if gap.Code == "keyboard_fail" || gap.Code == "sweep_fail" || broke {
			mark = "failed"
		}
		d.Lines = append(d.Lines, protocol.EvidenceLine{Text: evidenceText(reason), Mark: mark})
	}
	if facts.Repair {
		p.loop.rechecking = true
		i := p.start(e.Sequence, protocol.Item{Kind: protocol.ItemNotice, Text: strings.Join(lines, "\n"),
			Display: p.words[recheckFirst], Detail: &protocol.ItemDetail{Evidence: &d}})
		p.finish(i, protocol.ItemCompleted)
		return
	}
	if len(v.Gaps) > 0 {
		title = remainingGaps
	}
	if len(v.Gaps) == 0 && len(v.Checks) == 0 && !p.loop.wrote && !p.loop.checked {
		return
	}
	card := protocol.Item{Kind: protocol.ItemEvidence, Text: strings.Join(lines, "\n"), Display: p.words[title], Detail: &protocol.ItemDetail{Evidence: &d}}
	if len(d.Files) > 0 {
		if n, ok := p.loop.sizes[d.Files[0]]; ok {
			d.Bytes = new(n)
		}
	}
	d.Usage = core.ComparePlan(p.loop.startPlan, e.PlanReading)
	if len(v.Checks) > 0 && p.Preview != nil {
		if kind := p.Preview(card, e); kind != "" {
			card.Open = &protocol.ItemOpen{Kind: kind}
		}
	} else if p.loop.open != "" {
		card.Open = &protocol.ItemOpen{Kind: p.loop.open}
	}
	i := p.start(e.Sequence, card)
	p.finish(i, protocol.ItemCompleted)
	if len(v.Checks) > 0 && card.Open != nil {
		p.loop.verified = new(p.turn.Items[i])
	}
}

func VerifiedResult(run *Run) *protocol.Item {
	if run.loop == nil {
		return nil
	}
	return run.loop.verified
}

func evidenceText(s string) string {
	var b strings.Builder
	cells, cut := 0, 0
	for _, r := range s {
		n := runeCells(r)
		if n < 0 || unicode.Is(unicode.Cf, r) {
			r, n = ' ', 1
		}
		cells += n
		if cells > 88 {
			return b.String()[:cut] + "…"
		}
		b.WriteRune(r)
		if cells < 88 {
			cut = b.Len()
		}
	}
	return b.String()
}
