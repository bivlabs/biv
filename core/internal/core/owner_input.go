package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/memory/rules"
)

type OwnerInput struct {
	Pasted []memory.Span `json:"pasted,omitempty"`
}

type OwnerMark struct {
	Pasted []memory.Span `json:"pasted,omitempty"`
}

const maxPastedSpans = 64

func (o *OwnerInput) validate(text string) error {
	if o == nil {
		return nil
	}
	length := utf8.RuneCountInString(text)
	if len(o.Pasted) > maxPastedSpans {
		return fmt.Errorf("%w: owner input lists too many pasted spans", ErrInvalid)
	}
	for _, span := range o.Pasted {
		if span.Start < 0 || span.Start >= span.End || span.End > length {
			return fmt.Errorf("%w: owner input pasted span is outside its text", ErrInvalid)
		}
	}
	return nil
}

func (o *OwnerInput) clone() *OwnerInput {
	if o == nil {
		return nil
	}
	return &OwnerInput{Pasted: slices.Clone(o.Pasted)}
}

func ownerMark(text string, input *OwnerInput) *OwnerMark {
	if input == nil {
		return nil
	}
	spans := append(slices.Clone(input.Pasted), quotedSpans(text)...)
	slices.SortFunc(spans, func(a, b memory.Span) int { return a.Start - b.Start })
	merged := []memory.Span{}
	for _, span := range spans {
		if last := len(merged) - 1; last >= 0 && span.Start <= merged[last].End {
			merged[last].End = max(merged[last].End, span.End)
			continue
		}
		merged = append(merged, span)
	}
	if len(merged) == 0 {
		merged = nil
	}
	return &OwnerMark{Pasted: merged}
}

func quotedSpans(text string) []memory.Span {
	var spans []memory.Span
	offset, fence := 0, -1
	for _, line := range strings.SplitAfter(text, "\n") {
		length := utf8.RuneCountInString(line)
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "```"):
			if fence < 0 {
				fence = offset
			} else {
				spans = append(spans, memory.Span{Start: fence, End: offset + length})
				fence = -1
			}
		case fence < 0 && strings.HasPrefix(trimmed, ">") && length > 0:
			spans = append(spans, memory.Span{Start: offset, End: offset + length})
		}
		offset += length
	}
	if fence >= 0 && offset > fence {
		spans = append(spans, memory.Span{Start: fence, End: offset})
	}
	return spans
}

func (m *OwnerMark) pasted(start, end int) bool {
	for _, span := range m.Pasted {
		if start < span.End && span.Start < end {
			return true
		}
	}
	return false
}

func depthCorrection(text string, owner *OwnerMark) (level string, span memory.Span) {
	if owner == nil || len(owner.Pasted) != 0 {
		return "", span
	}
	words := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(text), ".!?。"))
	request := strings.TrimPrefix(strings.ToLower(words), "please ")
	for _, suffix := range []string{" 설명해 주세요", " 설명해주세요", " 설명해 줘", " 설명해줘"} {
		request = strings.TrimSuffix(request, suffix)
	}
	switch request {
	case "쉽게", "더 쉽게", "keep it simple", "make it simpler", "explain more simply", "explain in simpler terms":
		level = "simple"
	case "자세히", "더 자세히", "more detail", "more detail please", "explain in detail", "explain in more detail":
		level = "detailed"
	default:
		return "", span
	}
	span.Start = utf8.RuneCountInString(text[:strings.Index(text, words)])
	span.End = span.Start + utf8.RuneCountInString(words)
	return level, span
}

const correctionReason = "The owner corrected how Biv works"

func LearnedCorrection(m *memory.Metadata) bool {
	return m.Typed() && m.Kind == "inferred" && (m.Reason == correctionReason || m.Reason == memory.CorrectionLimitReason)
}

func learnFromOwnerLocked(ctx context.Context, e *Engine, j *journal, run Run) error {
	if !personalDepthRun(ctx, run) {
		return nil
	}
	if err := learnPersonalDepthLocked(ctx, e, j, run); err != nil {
		return err
	}
	return learnCorrectionsLocked(ctx, e, j, run)
}

type correctionText struct {
	sequence uint64
	text     string
	mark     *OwnerMark
}

func learnCorrectionsLocked(ctx context.Context, e *Engine, j *journal, run Run) error {
	j.mu.Lock()
	b, err := lastBriefLocked(j)
	j.mu.Unlock()
	if err != nil || b == nil || len(b.Corrected) == 0 {
		return err
	}
	if op, _ := runtools.PreferenceInstruction(run.Request.Prompt); op != "" {
		return nil
	}
	mode, err := memoryModeLocked(e.runs, e.Memory, run)
	if err != nil || mode != memory.MemoryOn {
		return err
	}
	texts, err := correctionTexts(j, run)
	if err != nil {
		return err
	}
	for _, c := range b.Corrected {
		outcome, err := correctionLocked(ctx, e, run, c, texts)
		if err != nil {
			return err
		}
		if outcome != "" {
			if err := j.append(Event{Kind: "research_memory", Text: "preference-" + c.Name + ": " + outcome}); err != nil {
				return err
			}
		}
	}
	return nil
}

func correctionTexts(j *journal, run Run) ([]correctionText, error) {
	var texts []correctionText
	seq, err := j.firstMemoryPrompt()
	if err != nil {
		return nil, err
	}
	if mark := ownerMark(run.Request.Prompt, run.Request.OwnerInput); seq != 0 && mark != nil {
		texts = append(texts, correctionText{seq, run.Request.Prompt, mark})
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for id := range j.index.applied {
		seq := j.index.first("instruction", id)
		if seq == 0 || j.index.hookBlocked[id] || j.index.withdrawn[id] {
			continue
		}
		ev, err := j.eventLocked(seq)
		if err != nil {
			return nil, err
		}
		if ev.Instruction != nil && ev.TaskMessage == nil && ev.Owner != nil {
			texts = append(texts, correctionText{seq, ev.Instruction.Text, ev.Owner})
		}
	}
	return texts, nil
}

func correctionLocked(ctx context.Context, e *Engine, run Run, c looprules.Correction, texts []correctionText) (string, error) {
	var found []memory.ExtractionSource
	pasted := false
	for _, t := range texts {
		if level, _ := depthCorrection(t.text, t.mark); level != "" {
			continue
		}
		for _, span := range rules.Occurrences(t.text, c.Quote) {
			pasted = pasted || t.mark.pasted(span[0], span[1])
			found = append(found, memory.ExtractionSource{RunID: string(run.ID), Sequence: t.sequence, Start: span[0], End: span[1]})
		}
	}
	if len(found) != 1 || pasted {
		return "dropped: the quote is not the owner's typed words, once", nil
	}
	name := "preference-" + c.Name
	project := memory.Key{Scope: "workspace", Workspace: run.Request.Workspace, ID: name}
	shared := memory.Key{Scope: "user", ID: name}
	keys, key := []memory.Key{project}, project
	if run.Request.MemoryScope == "all" {
		keys = append(keys, shared)
		if c.Everywhere && runtools.EverywhereWords(c.Quote) {
			key = shared
		}
	}
	change := memory.ExtractionChange{Op: "add", Type: "preference", Name: name, Scope: key.Scope, Kind: "inferred",
		Content: c.Rule, Reason: memory.CorrectionLimitReason, Sources: found}
	cited := map[memory.Source]bool{}
	var retire *memory.Entry
	if c.Withdraw {
		target, ok, err := correctionLive(e.Memory, keys)
		if err != nil || !ok {
			return "dropped: no kept correction has this name", err
		}
		key, change.Op, change.Scope, change.ExpectedRevision, change.Content = target.Key, "retract", target.Scope, target.Revision, ""
	} else {
		current, err := e.Memory.Get(key)
		switch {
		case err == nil && !current.Retracted && current.Metadata.Typed() && current.Metadata.Kind == "explicit":
			return "kept: the owner's own words already say it", nil
		case err == nil:
			change.Op, change.ExpectedRevision = "revise", current.Revision
			for _, s := range current.Metadata.Sources {
				cited[memory.Source{RunID: s.RunID, Sequence: s.Sequence}] = true
			}
		case !errors.Is(err, memory.ErrNotFound):
			return "", err
		}
		if key == shared {
			local, ok, err := correctionLive(e.Memory, []memory.Key{project})
			if err != nil {
				return "", err
			}
			if ok {
				retire = &local
				for _, s := range local.Metadata.Sources {
					if s.RunID != string(run.ID) && s.RunID != "" && len(change.Sources) < 8 {
						cited[memory.Source{RunID: s.RunID, Sequence: s.Sequence}] = true
						change.Sources = append(change.Sources, memory.ExtractionSource{RunID: s.RunID, Sequence: s.Sequence, Start: s.Start, End: s.End})
					}
				}
			}
		}
	}
	d := memoryDecider{workspace: run.Request.Workspace, extraction: run.ID, loopSource: found[0].Sequence, now: e.now(), location: time.Local, copies: memoryCopiesOf(e, run.Request.Workspace),
		source: func(s memory.Source) error {
			if s.RunID == string(run.ID) && s.Sequence == found[0].Sequence || cited[memory.Source{RunID: s.RunID, Sequence: s.Sequence}] {
				return nil
			}
			return errMemoryScope
		}}
	plan, rejected := e.planTypedLocked(ctx, &d, key, change)
	if rejected != nil {
		return "rejected " + rejected.reason, nil
	}
	if !c.Withdraw {
		if r := plan.change.UseCorrectionWords(); r != nil {
			return "rejected " + r.Reason, nil
		}
	}
	sum := sha256.Sum256([]byte(string(run.ID) + ":" + name))
	plan.change.RequestID = fmt.Sprintf("correct-%x", sum)
	origin := memory.Origin{Kind: "memory_policy", RunID: string(run.ID)}
	pair, _ := ctx.Value(pairingKey{}).(*control.Pairing)
	err := pair.TaskCommit(ctx, run.Request.ClientID, run.Request.Workspace, func() error {
		if _, err := e.Memory.Apply(ctx, plan.change, origin); err != nil || retire == nil {
			return err
		}
		meta := retire.Metadata.Clone()
		meta.Reason = "Moved to every project at the owner's word"
		_, err := e.Memory.Apply(ctx, memory.Change{Key: retire.Key, RequestID: fmt.Sprintf("correct-move-%x", sum),
			ExpectedRevision: retire.Revision, Retract: true, Metadata: meta}, origin)
		return err
	})
	if errors.Is(err, control.ErrForbidden) {
		return "", nil
	}
	return "", err
}

func correctionLive(ledger memoryGetter, keys []memory.Key) (memory.Entry, bool, error) {
	for _, key := range keys {
		entry, err := ledger.Get(key)
		switch {
		case errors.Is(err, memory.ErrNotFound):
		case err != nil:
			return entry, false, err
		case !entry.Retracted && LearnedCorrection(entry.Metadata):
			return entry, true, nil
		}
	}
	return memory.Entry{}, false, nil
}

func correctionRecall(ledger interface {
	Search(memory.Query) (memory.Snapshot, error)
}, q Request, b *looprules.Brief, at time.Time) (map[string]string, error) {
	if len(b.Corrected) == 0 || q.Loop.Version != 1 {
		return nil, nil
	}
	queries := []memory.Query{{Scope: "workspace", Workspace: q.Workspace, IncludeInactive: true, At: at}}
	if q.MemoryScope == "all" {
		queries = append(queries, memory.Query{Scope: "user", IncludeInactive: true, At: at})
	}
	var out map[string]string
	for _, query := range queries {
		snap, err := ledger.Search(query)
		if err != nil {
			return nil, err
		}
		for _, entry := range snap.Entries {
			if !LearnedCorrection(entry.Metadata) || entry.RecallReason(at) == "expired" {
				continue
			}
			if out == nil {
				out = map[string]string{}
			}
			out[strings.TrimPrefix(entry.ID, "preference-")] = entry.CorrectionRecallText()
		}
	}
	return out, nil
}
