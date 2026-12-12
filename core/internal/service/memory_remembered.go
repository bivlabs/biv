package service

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	p "github.com/bivlabs/biv/core/protocol"
)

func (m MemoryControl) Remembered(ctx context.Context, who control.Principal, q p.MemoryControlRef) (p.MemoryControlList, error) {
	out := p.MemoryControlList{Notes: []p.MemoryControlNote{}}
	r, _, err := m.target(ctx, who, q, "read")
	if err != nil {
		return out, err
	}
	query := scopeQuery(m.Threads.Engine, r, q.Scope)
	query.IncludeRetracted, query.IncludeInactive = true, true
	snap, err := m.Threads.Engine.SearchMemory(ctx, query)
	if err != nil {
		return out, err
	}
	unavailable := map[memory.Key]bool{}
	for _, excluded := range snap.Excluded {
		unavailable[excluded.Key] = unavailable[excluded.Key] || excluded.Reason == "source_unavailable"
	}
	now := time.Now().UTC()
	shown := make([]memory.Entry, 0, len(snap.Entries))
	newer := map[memory.Key]string{}
	for _, entry := range snap.Entries {
		meta := entry.Metadata
		switch {
		case entry.Erased || meta.Typed() && (meta.Type == "handoff" || meta.SelfLesson()):
			continue
		case entry.Retracted && meta != nil && meta.Forgotten:
			if entry.Content, err = forgottenText(m.Threads.Engine, entry); err != nil {
				return out, err
			}
		case entry.RecallReason(now) == "unresolved" && !unavailable[entry.Key]:
			history, err := m.Threads.Engine.Memory.History(entry.Key)
			if err != nil {
				return out, err
			}
			prior, ok := memory.NewerNote(history)
			if !ok {
				continue
			}
			newer[entry.Key] = entry.Content
			entry.Content, entry.Metadata, entry.UpdatedAt = prior.Change.Content, prior.Change.Metadata, prior.Time
		case entry.RecallReason(now) != "" || unavailable[entry.Key]:
			continue
		}
		shown = append(shown, entry)
	}
	files := core.OutdatedFiles(ctx, m.Threads.Engine, shown)
	for _, entry := range shown {
		n := rememberedNote(entry)
		if words, ok := newer[entry.Key]; ok {
			n.Outdated, n.Newer = memory.OutdatedNewerNote, words
		} else if file, ok := files[entry.Key]; ok {
			n.Outdated, n.File = file.Reason, file.Path
		}
		out.Notes = append(out.Notes, n)
	}
	slices.SortStableFunc(out.Notes, func(a, b p.MemoryControlNote) int {
		return cmp.Or(compareBool(a.Forgotten, b.Forgotten), cmp.Compare(originRank(a.Origin), originRank(b.Origin)),
			b.Since.Compare(*a.Since), cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

var origins = []struct{ kind, origin string }{{"explicit", "said"}, {"inferred", "worked_out"}, {"observed", "seen"}}

func originRank(origin string) int {
	if i := slices.IndexFunc(origins, func(o struct{ kind, origin string }) bool { return o.origin == origin }); i >= 0 {
		return i
	}
	return len(origins)
}

func compareBool(a, b bool) int {
	if a == b {
		return 0
	}
	if a {
		return 1
	}
	return -1
}

func rememberedNote(entry memory.Entry) p.MemoryControlNote {
	n := note(entry)
	n.Content = learnedRuleWords(entry.Content, entry.Metadata)
	since := entry.UpdatedAt
	n.Since = &since
	meta := entry.Metadata
	if meta == nil || meta.Type == memory.MarkType {
		return n
	}
	for _, o := range origins {
		if o.kind == meta.Kind {
			n.Origin = o.origin
		}
	}
	if n.Origin == "worked_out" {
		quotes := meta.OwnerQuotes()
		if len(quotes) > 0 && quotes[0] == n.Content {
			quotes = quotes[1:]
		}
		n.Evidence = quotes[:min(len(quotes), 8)]
	}
	n.OnDemand = !n.Forgotten && meta.Typed() && !meta.Bundled()
	return n
}

func forgottenText(e *core.Engine, entry memory.Entry) (string, error) {
	if entry.Metadata.Type == memory.MarkType {
		return entry.Metadata.Sources[0].Quote, nil
	}
	history, err := e.Memory.History(entry.Key)
	if err != nil {
		return "", err
	}
	for i := len(history) - 1; i >= 0; i-- {
		if change := history[i].Change; !change.Retract {
			return learnedRuleWords(change.Content, change.Metadata), nil
		}
	}
	return "", nil
}

func learnedRuleWords(content string, meta *memory.Metadata) string {
	if core.LearnedCorrection(meta) {
		if quotes := meta.OwnerQuotes(); len(quotes) > 0 {
			return quotes[0]
		}
	}
	return content
}
