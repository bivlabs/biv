package present

import (
	"cmp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/protocol"
)

const partLineMax = 80

func partSpawned(p *Run, e core.Event) {
	if p.loop == nil || e.TaskResult == nil {
		return
	}
	run := e.TaskResult.Run
	partStart(p, e.Sequence, 0, run.ID, partLineOf(run), run.CreatedAt, trialOf(p, run))
}

func partTeam(p *Run, e core.Event) {
	if p.loop == nil || e.Team == nil {
		return
	}
	for k, run := range e.Team.Members {
		partStart(p, e.Sequence, k, run.ID, partLineOf(run), run.CreatedAt, nil)
	}
}

func partGraph(p *Run, e core.Event) {
	if p.loop == nil || e.Graph == nil {
		return
	}
	for _, node := range e.Graph.Nodes {
		for _, n := range e.Graph.Request.Nodes {
			if n.Task.RequestID == node.TaskRequestID {
				if p.loop.partLines == nil {
					p.loop.partLines = map[core.RunID]string{}
				}
				p.loop.partLines[node.RunID] = n.Task.Line
			}
		}
	}
}

func partGraphProgress(p *Run, e core.Event) {
	g := e.GraphProgress
	if p.loop == nil || g == nil || g.State != core.GraphRunning || g.RunID == "" {
		return
	}
	partStart(p, e.Sequence, 0, g.RunID, p.loop.partLines[g.RunID], e.Time, nil)
}

func partResult(p *Run, e core.Event) {
	p.supersedeCandidate(e)
	r := e.TaskResult
	if p.loop == nil || r == nil || r.Run.State == core.Running {
		return
	}
	i := partStart(p, e.Sequence, 0, r.Run.ID, partLineOf(r.Run), r.Run.CreatedAt, trialOf(p, r.Run))
	item := &p.turn.Items[i]
	var detail protocol.ItemDetail
	if item.Detail != nil {
		detail = *item.Detail
	}
	detail.Output = r.Output
	item.Detail = &detail
	p.finish(i, partState(r.Run))
}

func partsEnd(p *Run) {
	for i := range p.turn.Items {
		if item := p.turn.Items[i]; item.Kind == protocol.ItemPart && item.State == protocol.ItemRunning {
			p.finish(i, protocol.ItemResultUnknown)
		}
	}
}

func partStart(p *Run, seq uint64, member int, id core.RunID, line string, started time.Time, trial *protocol.TrialDetail) int {
	l := p.loop
	if i, ok := l.parts[id]; ok {
		return i
	}
	title := partLine(line)
	if title == "" {
		title = strings.Replace(p.words[partUntitled].Title, "#1", strconv.Itoa(len(l.parts)+1), 1)
	}
	suffix := strconv.FormatUint(seq, 10)
	if member > 0 {
		suffix += "." + strconv.Itoa(member+1)
	}
	item := protocol.Item{ID: protocol.ItemID(string(p.turn.ID) + ":" + suffix), Turn: p.turn.ID, Kind: protocol.ItemPart,
		State: protocol.ItemRunning, Display: protocol.Display{Title: title},
		Detail: &protocol.ItemDetail{Part: &protocol.PartDetail{Started: started}, Trial: trial}}
	p.turn.Items = append(p.turn.Items, item)
	p.itemChange(ItemStarted, item)
	if l.parts == nil {
		l.parts = map[core.RunID]int{}
	}
	l.parts[id] = len(p.turn.Items) - 1
	return l.parts[id]
}

func partLineOf(run core.Run) string {
	if run.TaskRequest == nil {
		return ""
	}
	return run.TaskRequest.Line
}

func partLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= partLineMax {
		return s
	}
	return string([]rune(s)[:partLineMax-1]) + "…"
}

func partState(run core.Run) protocol.ItemState {
	switch run.State {
	case core.Completed:
		return protocol.ItemCompleted
	case core.Failed:
		if run.Failure == nil || run.Failure.Category != "rate_limit" {
			return protocol.ItemFailed
		}
	}
	return protocol.ItemResultUnknown
}

func trialOf(p *Run, run core.Run) *protocol.TrialDetail {
	if run.TaskRequest == nil || run.TaskRequest.TrialOf == "" {
		return nil
	}
	way := run.TaskRequest.TrialOf
	return &protocol.TrialDetail{Way: cmp.Or(p.loop.briefWayNames[way], way)}
}

func trialNotice(p *Run, e core.Event) {
	if p.loop == nil {
		return
	}
	var detail protocol.ItemDetail
	switch {
	case e.Kind == "trial_opened" && e.Text != "":
		detail.Trial = &protocol.TrialDetail{Way: cmp.Or(p.loop.briefWayNames[e.Text], e.Text), Opened: true}
	case e.Kind == "trials_settled" && e.Trials != nil && e.Trials.Combined:
		detail.TrialPick = &protocol.TrialPickDetail{Kept: cmp.Or(p.loop.briefWayNames[e.Trials.Way], e.Trials.Way), PutAway: len(e.Trials.Moved)}
	default:
		return
	}
	item := protocol.Item{ID: protocol.ItemID(string(p.turn.ID) + ":" + strconv.FormatUint(e.Sequence, 10)), Turn: p.turn.ID,
		Kind: protocol.ItemNotice, State: protocol.ItemRunning, Detail: &detail}
	p.turn.Items = append(p.turn.Items, item)
	p.itemChange(ItemStarted, item)
	p.finish(len(p.turn.Items)-1, protocol.ItemCompleted)
}
