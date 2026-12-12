package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/memory/rules"
	"github.com/bivlabs/biv/core/internal/provider"
)

type MemoryPresumption struct {
	Revision    uint64                `json:"revision"`
	Sessions    []string              `json:"sessions"`
	ConfirmedIn string                `json:"confirmed_in"`
	Evidence    []PresumptionEvidence `json:"evidence"`
}

type PresumptionEvidence struct {
	Session string        `json:"session"`
	Said    time.Time     `json:"said"`
	Source  memory.Source `json:"source"`
}

type MemoryDecisionCounts struct {
	Presumed int               `json:"presumed"`
	Identity int               `json:"identity,omitempty"`
	Self     *MemorySelfCounts `json:"self,omitempty"`
}

func ownerSessionLocked(runs map[RunID]*activeRun, run Run) string {
	if run.RootRunID != "" && run.RootRunID != run.ID {
		if root := runs[run.RootRunID]; root != nil {
			root.journal.mu.Lock()
			run = root.journal.run
			root.journal.mu.Unlock()
		}
	}
	switch {
	case run.Request.Goal != nil:
		return "goal:" + run.Request.Goal.ID
	case run.SessionID != "":
		return string(run.SessionID)
	}
	return string(run.ID)
}

func (e *Engine) ownerSession(run Run) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return ownerSessionLocked(e.runs, run)
}

func sourceSessionLocked(goals map[string]*goalJournal, runs map[RunID]*activeRun, source memory.Source) string {
	switch {
	case source.GoalID != "":
		return "goal:" + source.GoalID
	case source.RunID != "":
		if goals[source.RunID] != nil {
			return "goal:" + source.RunID
		}
		active := runs[RunID(source.RunID)]
		if active == nil {
			return ""
		}
		active.journal.mu.Lock()
		run := active.journal.run
		active.journal.mu.Unlock()
		return ownerSessionLocked(runs, run)
	}
	return ""
}

func presumptionLocked(goals map[string]*goalJournal, runs map[RunID]*activeRun, sources []memory.Source, times map[memory.Source]time.Time, prior *memory.Presumption) *memory.Presumption {
	return memory.CountPresumption(sources, func(source memory.Source) string { return sourceSessionLocked(goals, runs, source) }, times, prior)
}

func presumptionSessionsLocked(ctx context.Context, e *Engine) *memory.Sessions {
	records, err := e.Memory.Records()
	if err != nil {
		return nil
	}
	sessions := &memory.Sessions{Of: map[memory.Source]string{}, Times: map[memory.Source]time.Time{}}
	for _, record := range records {
		if meta := record.Change.Metadata; meta.Typed() && meta.Presumption != nil {
			for _, source := range meta.AllSources() {
				if _, seen := sessions.Of[source]; seen {
					continue
				}
				sessions.Of[source] = sourceSessionLocked(e.goals, e.runs, source)
				if facts, err := e.sourceFactsLocked(ctx, source); err == nil {
					sessions.Times[source] = facts.time
				}
			}
		}
	}
	return sessions
}

func (e *Engine) confirmationLocked(ctx context.Context, entry memory.Entry) *MemoryPresumption {
	if entry.Retracted || !entry.Metadata.Presumed() {
		return nil
	}
	history, err := e.Memory.History(entry.Key)
	if err != nil {
		return nil
	}
	index := slices.IndexFunc(history, func(record memory.Record) bool { return record.Revision == entry.Revision })
	if index > 0 && !history[index-1].Change.Retract && history[index-1].Change.Metadata.Presumed() {
		return nil
	}
	report := &MemoryPresumption{Revision: entry.Revision, Sessions: entry.Metadata.Presumption.Sessions,
		ConfirmedIn: entry.Metadata.Presumption.ConfirmedIn, Evidence: []PresumptionEvidence{}}
	for _, source := range entry.Metadata.Sources {
		if source.Speaker != "owner" {
			continue
		}
		evidence := PresumptionEvidence{Session: sourceSessionLocked(e.goals, e.runs, source), Source: source}
		if facts, err := e.sourceFactsLocked(ctx, source); err == nil {
			evidence.Said = facts.time
		}
		report.Evidence = append(report.Evidence, evidence)
	}
	return report
}

func presumptionLimit(entry memory.Entry, caller, session string) string {
	switch {
	case !entry.Metadata.Presumed():
		return "presumed"
	case caller == "subtask":
		return "subtask"
	case caller != "owner":
		return "caller"
	case entry.Metadata.Presumption.ConfirmedIn == session:
		return "confirming_session"
	}
	return ""
}

func memoryCaller(run Run, request Request) string {
	switch {
	case run.ParentRunID != "":
		return "subtask"
	case request.AgentClient:
		return "agent"
	}
	return "owner"
}

func memoryFailureReason(event Event) string {
	if event.Recovery != nil {
		return event.Recovery.FailureReason
	}
	if event.Run != nil && event.Run.Failure != nil {
		return event.Run.Failure.FailureReason
	}
	return ""
}

func independentVerdict(run Run) bool {
	if run.State != Completed {
		return false
	}
	if ref := run.Request.ReviewReference; ref != nil {
		return ref.RunID != "" && ref.RunID != run.ID
	}
	task := run.TaskRequest
	return task != nil && run.ParentRunID != "" && run.ParentRunID != run.ID &&
		(task.Role == "review" || task.Role == "critical-review" && task.ModelSlot == "review")
}

type MemorySelfCounts struct {
	Sustain int `json:"sustain"`
	Improve int `json:"improve"`
}

type MemorySelfDecision struct {
	Side        string   `json:"side"`
	Units       []string `json:"units"`
	ConfirmedIn string   `json:"confirmed_in,omitempty"`
}

func selfDecision(entry memory.Entry) *MemorySelfDecision {
	if !entry.Metadata.SelfLesson() {
		return nil
	}
	return &MemorySelfDecision{Side: entry.Metadata.Side, Units: entry.Metadata.Self.Units, ConfirmedIn: entry.Metadata.Self.ConfirmedIn}
}

func countDecisionItems(items []MemoryDecisionItem) MemoryDecisionCounts {
	var counts MemoryDecisionCounts
	for _, item := range items {
		if item.Presumed != nil {
			counts.Presumed++
		}
		if item.Status == "adopted" && item.Entry != nil && item.Entry.Metadata.Type == "identity" {
			counts.Identity++
		}
		if item.Self != nil && (item.Status == "adopted" || item.Status == "held") {
			if counts.Self == nil {
				counts.Self = &MemorySelfCounts{}
			}
			switch item.Self.Side {
			case "sustain":
				counts.Self.Sustain++
			case "improve":
				counts.Self.Improve++
			}
		}
	}
	return counts
}

func selfUnitsLocked(goals map[string]*goalJournal, runs map[RunID]*activeRun, sources []memory.Source, times map[memory.Source]time.Time) *memory.Self {
	newest := map[string]time.Time{}
	for _, source := range sources {
		if source.Evidence == "" {
			continue
		}
		unit := sourceSessionLocked(goals, runs, source)
		if unit == "" {
			continue
		}
		if at, seen := newest[unit]; !seen || times[source].After(at) {
			newest[unit] = times[source]
		}
	}
	self := &memory.Self{Units: []string{}}
	for unit := range newest {
		self.Units = append(self.Units, unit)
	}
	sort.Slice(self.Units, func(i, j int) bool {
		a, b := self.Units[i], self.Units[j]
		if !newest[a].Equal(newest[b]) {
			return newest[a].Before(newest[b])
		}
		return a < b
	})
	if len(self.Units) >= 2 {
		self.ConfirmedIn = self.Units[len(self.Units)-1]
	}
	return self
}

const developmentDirection = "The owner supplied a specific development command."

func experienceObservation(q Request) (looprules.Experience, string) {
	quote := ""
	var exp looprules.Experience
	mark := ownerMark(q.Prompt, q.OwnerInput)
	if q.AgentClient || mark == nil || len(mark.Pasted) != 0 {
		return exp, quote
	}
	text := strings.ToLower(q.Prompt)
	for _, s := range []struct {
		phrase string
		level  looprules.ExperienceLevel
	}{{"i am a beginner", looprules.Novice}, {"i'm new to programming", looprules.Novice}, {"개발이 처음", looprules.Novice}, {"i have some programming experience", looprules.Some}, {"i am an experienced developer", looprules.Experienced}, {"i'm an experienced developer", looprules.Experienced}, {"숙련된 개발자", looprules.Experienced}} {
		if strings.Contains(text, s.phrase) {
			exp.Correction = s.level
			quote = s.phrase
			break
		}
	}
	for _, s := range []string{"go test ", "cargo test", "npm run ", "pytest ", "go build ", "go vet "} {
		if strings.Contains(text, s) {
			exp.Inferred = looprules.Some
			if quote == "" {
				quote = strings.TrimSpace(s)
			}
			break
		}
	}
	if quote != "" {
		runes := []rune(q.Prompt)
		offset := strings.Index(text, quote)
		start := utf8.RuneCountInString(text[:offset])
		quote = string(runes[start : start+utf8.RuneCountInString(quote)])
	}
	return exp, quote
}

func settleAndLearnLocked(ctx context.Context, e *Engine, j *journal, audit *CompletionAudit, verdict *Event) (bool, error) {
	settled, err := j.settle(ctx, audit, verdict)
	if !settled || err != nil {
		return settled, err
	}
	run, _ := j.state()
	q := run.Request
	if err := learnFromOwnerLocked(ctx, e, j, run); err != nil {
		return true, err
	}
	if q.Loop.Version != 1 || !q.AllowMemoryWrite || (q.MemoryScope != "workspace" && q.MemoryScope != "all") {
		return true, nil
	}
	mode, err := memoryModeLocked(e.runs, e.Memory, run)
	if err != nil || mode != memory.MemoryOn {
		return true, err
	}
	j.mu.Lock()
	b, err := lastBriefLocked(j)
	positions := slices.Clone(j.index.selected["research_read"])
	j.mu.Unlock()
	if b == nil || err != nil {
		return true, err
	}
	record := func(key, reason string) error {
		return j.append(Event{Kind: "research_memory", Text: key + ": " + reason})
	}
	decide := func(key, typ, kind, content string, seq uint64, start, end int) error {
		k := MemoryProjectKey(e, memory.Key{Scope: "workspace", Workspace: q.Workspace, ID: key})
		proposal := memory.ExtractionChange{Op: "add", Type: typ, Name: key, Scope: "workspace", Kind: kind, Content: content, Reason: "Observed during this turn", Sources: []memory.ExtractionSource{{RunID: string(run.ID), Sequence: seq, Start: start, End: end}}}
		if old, err := e.Memory.Get(k); err == nil {
			if typ == "fact" && (old.Content == content || old.Metadata != nil && old.Metadata.Kind == "explicit" && kind != "explicit") {
				return nil
			}
			proposal.Op, proposal.ExpectedRevision = "revise", old.Revision
		}
		d := &memoryDecider{workspace: q.Workspace, extraction: run.ID, loopSource: seq, origin: memory.Origin{Kind: "memory_policy", RunID: string(run.ID)}, now: e.now(), location: time.Local, copies: memoryCopiesOf(e, q.Workspace),
			requestID: func(_, _ int) string { return key }, key: func(other memory.Key) error {
				if k != other {
					return errMemoryScope
				}
				return nil
			}, source: func(s memory.Source) error {
				if s.RunID != string(run.ID) || s.Sequence != seq {
					return errMemoryScope
				}
				return nil
			}}
		item := e.decideMemoryItemLocked(ctx, d, 0, memory.ExtractionItem{Change: proposal})
		return record(key, strings.TrimSpace(item.Status+" "+item.Reason))
	}
	seen := map[string]bool{}
	for _, lesson := range b.Learned {
		key := topicLesson(lesson.Item)
		if seen[key] {
			continue
		}
		var matched bool
		for _, seq := range positions {
			pos, start, end, err := researchQuote(j, seq, lesson.Quote)
			if err != nil {
				return true, err
			}
			if pos == 0 {
				continue
			}
			if err := decide(key, "lesson", "observed", lesson.Takeaway, pos, start, end); err != nil {
				return true, err
			}
			matched = true
			seen[key] = true
			break
		}
		if !matched {
			if err := record(key, "dropped: quote not found in a successful source read"); err != nil {
				return true, err
			}
		}
	}
	exp, quote := experienceObservation(q)
	if exp != (looprules.Experience{}) {
		seq, err := j.firstMemoryPrompt()
		if err != nil || seq == 0 {
			return true, err
		}
		facts, err := e.sourceFactsLocked(ctx, memory.Source{RunID: string(run.ID), Sequence: seq})
		if err != nil {
			return true, err
		}
		if facts.record.Event != nil && facts.record.Event.Message != nil && facts.record.Event.Message.Role == provider.User && facts.speaker == "owner" {
			spans := rules.Occurrences(facts.text, quote)
			if len(spans) == 1 {
				kind, content := "observed", developmentDirection
				if exp.Correction != "" {
					kind, content = "explicit", string(exp.Level())
				}
				return true, decide("fact-user-experience", "fact", kind, content, seq, spans[0][0], spans[0][1])
			}
		}
	}
	return true, nil
}

const depthFact = "fact-explanation-depth"

func personalDepthRun(ctx context.Context, run Run) bool {
	q := run.Request
	return q.Loop.Version == 1 && !q.AgentClient && q.Goal == nil && q.Import == nil &&
		(q.MemoryScope == "all" || q.MemoryScope == "workspace") && runPaired(ctx, run)
}

func currentDepth(j *journal, run Run) (string, memory.ExtractionSource, error) {
	source := memory.ExtractionSource{RunID: string(run.ID)}
	level, span := depthCorrection(run.Request.Prompt, ownerMark(run.Request.Prompt, run.Request.OwnerInput))
	if level != "" {
		seq, err := j.firstMemoryPrompt()
		if err != nil || seq == 0 {
			return "", source, err
		}
		source.Sequence, source.Start, source.End = seq, span.Start, span.End
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	var latest uint64
	for id := range j.index.applied {
		seq := j.index.first("instruction", id)
		if seq <= latest || j.index.hookBlocked[id] || j.index.withdrawn[id] {
			continue
		}
		ev, err := j.eventLocked(seq)
		if err != nil {
			return "", source, err
		}
		if ev.Instruction == nil || ev.TaskMessage != nil {
			continue
		}
		if next, span := depthCorrection(ev.Instruction.Text, ev.Owner); next != "" {
			latest = seq
			level, source.Sequence, source.Start, source.End = next, seq, span.Start, span.End
		}
	}
	return level, source, nil
}

func learnPersonalDepthLocked(ctx context.Context, e *Engine, j *journal, run Run) error {
	mode, err := memoryModeLocked(e.runs, e.Memory, run)
	if err != nil || mode != memory.MemoryOn {
		return err
	}
	level, source, err := currentDepth(j, run)
	if err != nil || level == "" {
		return err
	}
	key := MemoryProjectKey(e, memory.Key{Scope: "workspace", Workspace: run.Request.Workspace, ID: depthFact})
	change := memory.ExtractionChange{Op: "add", Type: "fact", Name: key.ID, Scope: key.Scope,
		Kind: "explicit", Content: level, Reason: "Owner requested this explanation depth", Sources: []memory.ExtractionSource{source}}
	if old, err := e.Memory.Get(key); err == nil {
		if old.Content == level && isDepthFact(old) && old.RecallReason(e.now()) == "" {
			return nil
		}
		change.Op, change.ExpectedRevision = "revise", old.Revision
	} else if !errors.Is(err, memory.ErrNotFound) {
		return err
	}
	d := memoryDecider{workspace: run.Request.Workspace, extraction: run.ID, loopSource: source.Sequence, now: e.now(), location: time.Local, copies: memoryCopiesOf(e, run.Request.Workspace),
		source: func(s memory.Source) error {
			if s.RunID != source.RunID || s.Sequence != source.Sequence {
				return errMemoryScope
			}
			return nil
		}}
	plan, rejected := e.planTypedLocked(ctx, &d, key, change)
	if rejected != nil {
		return j.append(Event{Kind: "research_memory", Text: key.ID + ": rejected " + rejected.reason})
	}
	plan.change.RequestID = fmt.Sprintf("depth-%x", sha256.Sum256([]byte(source.RunID)))
	pair, _ := ctx.Value(pairingKey{}).(*control.Pairing)
	err = pair.TaskCommit(ctx, run.Request.ClientID, key.Workspace, func() error {
		_, err := e.Memory.Apply(ctx, plan.change, memory.Origin{Kind: "memory_policy", RunID: source.RunID})
		return err
	})
	if errors.Is(err, control.ErrForbidden) {
		return nil
	}
	return err
}

func isDepthFact(entry memory.Entry) bool {
	return entry.Origin.Kind == "memory_policy" && entry.Metadata.Typed() && entry.Metadata.Type == "fact" &&
		entry.Metadata.Kind == "explicit" && len(entry.Metadata.Sources) == 1 &&
		entry.Metadata.Sources[0].Speaker == "owner" && entry.Metadata.Sources[0].RunID == entry.Origin.RunID
}

func depthInputLocked(ctx context.Context, e *Engine, j *journal, run Run, mode memory.ControlMode) (string, error) {
	if mode == memory.MemoryOff || !personalDepthRun(ctx, run) {
		return "", nil
	}
	level, _, err := currentDepth(j, run)
	if err != nil {
		return "", err
	}
	if level == "" {
		key := MemoryProjectKey(e, memory.Key{Scope: "workspace", Workspace: run.Request.Workspace, ID: depthFact})
		entry, err := e.Memory.Get(key)
		switch {
		case errors.Is(err, memory.ErrNotFound):
		case err != nil:
			return "", err
		case isDepthFact(entry) && entry.RecallReason(e.now()) == "" && projectionLimit(run, run.Request, entry) == "" &&
			checkMemorySourcesLocked(e.sourceFactsLocked, ctx, memory.Change{Key: key, Metadata: entry.Metadata}) == nil:
			level = entry.Content
		}
	}
	if level != "detailed" {
		level = "simple"
	}
	return "\n\nexplanation_depth=" + level + "\nFor simple, give a short everyday explanation; for detailed, explain the steps and reasons. This changes detail only. Keep the reply language and Biv's voice; in Korean address the person as 주인님 and use the 해요 style.", nil
}
