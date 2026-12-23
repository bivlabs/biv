package present

import (
	"strconv"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present/plainwords"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

type Lang string

const (
	Korean  Lang = "ko"
	English Lang = "en"
)

func LiveLanguage(run core.Run, fallback Lang) Lang {
	if run.DisplayLanguage != "" {
		return Lang(run.DisplayLanguage)
	}
	return fallback
}

type Run struct {
	turn               protocol.Turn
	approvals          []protocol.Approval
	questions          []protocol.Question
	pending            map[string]gateIndex
	asking             map[string]gateIndex
	tools              map[string]*toolCall
	callItems          []int
	itemKind           func(string) protocol.ItemKind
	previews           map[string]preview
	replyText, thought textStream
	words              *phrases
	zone               *time.Location
	changes            []Change
	loop               *loopView
	wordsPolicy        plainwords.Policy
	pageChecks         map[string]string
	pendingReply       *core.Event
	researching        bool
	route              routeFacts
	memoryUsedKeys     map[string]bool
	memoryUsedItem     int
	Preview            func(protocol.Item, core.Event) string
}

type gateIndex struct{ gate, item int }

func NewRun(lang Lang, itemKind func(string) protocol.ItemKind) *Run {
	return NewRunIn(lang, itemKind, time.Local)
}

func NewRunIn(lang Lang, itemKind func(string) protocol.ItemKind, zone *time.Location) *Run {
	if itemKind == nil {
		itemKind = func(string) protocol.ItemKind { return protocol.ItemTool }
	}
	p := &Run{words: &en, zone: zone, itemKind: itemKind, pending: make(map[string]gateIndex), asking: make(map[string]gateIndex),
		tools: make(map[string]*toolCall), previews: make(map[string]preview)}
	if lang == Korean {
		p.words = &ko
	}
	return p
}

var handlers = map[string]func(*Run, core.Event){
	"context_route_changed": (*Run).routeSwitch,
	"model_recovery":        routeRecovery,
	"state":                 (*Run).state,
	"message":               (*Run).message,
	"task_result":           partResult,
	"task_spawned":          partSpawned,
	"trial_opened":          trialNotice,
	"trials_settled":        trialNotice,
	"team_created":          partTeam,
	"graph_submitted":       partGraph,
	"graph_progress":        partGraphProgress,
	"text_delta":            (*Run).textDelta,
	"thinking_delta":        (*Run).thinkingDelta,
	"research_notice":       (*Run).researchNotice,
	"research_waiver":       (*Run).researchNotice,
	"question_recalled":     (*Run).researchNotice,
	"brief":                 (*Run).planChange,
	"todo":                  (*Run).planChange,
	"completion_verdict":    (*Run).checkedVerdict,
	"research_read":         (*Run).loopObservation,
	"research_shared":       helperSharedSource,
	"browser_read":          (*Run).loopObservation,
	"browser_action":        (*Run).loopObservation,
	"file_write_finished":   (*Run).loopObservation,
	"file_write_unobserved": (*Run).loopObservation,
	"computer_notice":       (*Run).computerNotice,
	"ext_notice":            (*Run).extensionNotice,
	"pictures_kept":         picturesKept,
	"memory_projection":     memoryUsed,
	"pictures_held":         picturesHeld,
	"save_point":            (*Run).saveNotice,
	"turn_range":            (*Run).saveNotice,
	"turn_undo":             (*Run).undoNotice,
	"model_request":         (*Run).modelRequest,
	"tool_call_preview":     (*Run).toolPreview,
	"tool_started":          (*Run).toolStarted,
	"command_output":        (*Run).commandOutput,
	"command_output_chunk":  (*Run).commandChunk,
	"command_finished":      (*Run).commandFinished,
	"approval_requested":    (*Run).approvalRequested,
	"approval_decided":      (*Run).approvalDecided,
	"question_requested":    (*Run).questionRequested,
	"question_answered":     (*Run).questionAnswered,
}

func Handled(kind string) bool { return handlers[kind] != nil }

func (p *Run) supersedeCandidate(_ core.Event) {
	if p.loop != nil && p.loop.held {
		p.foldReply()
		p.endHeld(true)
	}
}

func (p *Run) Apply(e core.Event) []Change {
	if p.loop != nil {
		switch e.Kind {
		case "research_attempt", "research_read", "research_discovery", "research_notice":
			p.researching = true
		case "brief":
			if e.Brief != nil {
				p.pageChecks = nil
				for _, c := range e.Brief.Checks {
					if c.Kind == "page" {
						if p.pageChecks == nil {
							p.pageChecks = map[string]string{}
						}
						p.pageChecks[c.ID] = c.Target
					}
				}
			}
		case "file_write_finished":
			if f := e.File; f != nil && f.Outcome == "applied" {
				p.wordsPolicy.Artifact(f.Path)
			}
		}
	}
	if handle := handlers[e.Kind]; handle != nil && p.turn.EndedAt == nil {
		p.observeStage(e)
		handle(p, e)
		if e.Hold != nil && e.Run != nil && e.Run.State == core.AnswerReady {
			p.state(e)
		}
	}
	out := p.changes
	p.changes = nil
	return out
}

func Convert(lang Lang, events []core.Event, itemKind func(string) protocol.ItemKind) (protocol.Turn, []protocol.Approval, []protocol.Question) {
	return ConvertIn(lang, events, itemKind, time.Local)
}

func ConvertIn(lang Lang, events []core.Event, itemKind func(string) protocol.ItemKind, zone *time.Location) (protocol.Turn, []protocol.Approval, []protocol.Question) {
	return ConvertWithPreview(lang, events, itemKind, zone, nil)
}

func ConvertWithPreview(lang Lang, events []core.Event, itemKind func(string) protocol.ItemKind, zone *time.Location, resolve func(protocol.Item, core.Event) string) (protocol.Turn, []protocol.Approval, []protocol.Question) {
	if zone == nil {
		zone = time.Local
	}
	p := NewRunIn(lang, itemKind, zone)
	p.Preview = resolve
	for _, e := range events {
		p.Apply(e)
	}
	return p.turn, p.approvals, p.questions
}

func (p *Run) start(seq uint64, item protocol.Item) int {
	item.Turn = p.turn.ID
	item.ID = protocol.ItemID(string(item.Turn) + ":" + strconv.FormatUint(seq, 10))
	item.State = protocol.ItemRunning
	p.turn.Items = append(p.turn.Items, item)
	p.itemChange(ItemStarted, item)
	return len(p.turn.Items) - 1
}

func (p *Run) finish(i int, state protocol.ItemState) {
	item := &p.turn.Items[i]
	item.State = state
	p.itemChange(ItemCompleted, *item)
}

func HeaderState(state core.State) protocol.TurnState {
	switch state {
	case core.Running:
		return protocol.TurnRunning
	case core.Completed:
		return protocol.TurnCompleted
	case core.NeedsAnswer:
		return protocol.TurnWaiting
	case core.AnswerReady:
		return protocol.TurnStopped
	case core.Cancelled, core.Interrupted:
		return protocol.TurnStopped
	case core.Failed:
		return protocol.TurnFailed
	default:
		return ""
	}
}

func (p *Run) state(e core.Event) {
	r := e.Run
	if r == nil {
		return
	}
	p.turn.ID, p.turn.Thread = protocol.TurnID(r.ID), protocol.ThreadID(r.SessionID)
	p.turn.StartedAt = r.CreatedAt
	state := HeaderState(r.State)
	switch state {
	case protocol.TurnRunning:
		if r.Request.Loop.Version == 1 && p.loop == nil {
			p.loop = &loopView{}
			p.wordsPolicy = plainwords.Policy{Person: make(plainwords.Vocabulary), Korean: p.words == &ko}
			p.wordsPolicy.Person.Learn(r.Request.Prompt)
			if r.Request.Auth == provider.OAuth {
				p.turn.Provider = string(r.Request.Provider)
			}
		}
		p.active()
		return
	case protocol.TurnCompleted:
		p.turn.Display = p.words[completed]
	case protocol.TurnStopped:
		p.turn.Display = p.words[stopped]
	case protocol.TurnFailed:
		d := p.words[failed]
		switch {
		case r.Failure != nil && r.Failure.Reason == provider.ClaudeCodeTooOld:
			d = p.words[claudeCodeTooOld]
		case r.Failure != nil && r.Failure.RetrySafe:
			d.Next = p.words[retry].Next
		}
		i := p.start(e.Sequence, protocol.Item{Kind: protocol.ItemError, Display: d})
		p.finish(i, protocol.ItemFailed)
		p.turn.Display = d
	default:
		return
	}
	p.turn.State, p.turn.EndedAt = state, new(e.Time)
	for _, a := range p.approvals {
		if i, ok := p.pending[a.ID]; ok {
			p.resolve(i, protocol.DecisionExpired)
		}
	}
	for _, q := range p.questions {
		if i, ok := p.asking[q.ID]; ok {
			p.resolveQuestion(i, nil)
		}
	}
	if state != protocol.TurnCompleted && p.loop != nil && !p.loop.folded {
		p.supersedeCandidate(e)
	}
	p.endStreams()
	p.endHeld(false)
	if p.loop != nil && p.loop.hasPlan {
		p.finish(p.loop.index, protocol.ItemCompleted)
	}
	if p.loop != nil && p.loop.sourceOpen {
		p.finish(p.loop.sourceIndex, protocol.ItemCompleted)
	}
	for _, i := range p.callItems {
		item := &p.turn.Items[i]
		if item.State == protocol.ItemRunning {
			item.Display = p.words[unfinished]
			p.finish(i, protocol.ItemResultUnknown)
		}
	}
	routeEnd(p, e)
	partsEnd(p)
	p.turnChange(TurnCompleted)
}

func (p *Run) active() {
	state, d := protocol.TurnRunning, p.words[running]
	if len(p.pending) != 0 {
		state, d = protocol.TurnWaiting, p.words[waiting]
	} else if len(p.asking) != 0 {
		state, d = protocol.TurnWaiting, p.words[waitingAnswer]
	}
	if p.turn.State == state && p.turn.Display == d {
		return
	}
	kind := TurnUpdated
	if p.turn.State == "" {
		kind = TurnStarted
	}
	p.turn.State, p.turn.Display = state, d
	p.turnChange(kind)
}
