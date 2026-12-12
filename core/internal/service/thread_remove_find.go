package service

import (
	"cmp"
	"context"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/removal"
	p "github.com/bivlabs/biv/core/protocol"
)

func (s *ThreadRemoval) targets(ctx context.Context, run core.Run, args runtools.RemoveConversationArgs, now time.Time) ([]removalTarget, error) {
	workspace := run.Request.Workspace
	var live, removed []removalTarget
	if args.Action != runtools.RemoveRestore {
		var err error
		if live, err = s.liveTargets(workspace); err != nil {
			return nil, err
		}
	}
	if args.Action != runtools.RemoveRemove {
		removed = s.removedTargets(workspace, now)
	}
	if args.Conversation != "" {
		if _, ok := s.offered[run.ID][p.ThreadID(args.Conversation)]; !ok {
			return nil, nil
		}
		all := append(live, removed...)
		return slices.DeleteFunc(all, func(t removalTarget) bool { return t.candidate.ID != args.Conversation }), nil
	}
	words := removalWords(args.Words)
	all := append(live, removed...)
	if same := slices.DeleteFunc(slices.Clone(all), func(t removalTarget) bool { return removalWords(t.candidate.Title) != words }); len(same) > 0 {
		return same, nil
	}
	if held := slices.DeleteFunc(slices.Clone(all), func(t removalTarget) bool {
		return !strings.Contains(removalWords(t.candidate.Title), words)
	}); len(held) > 0 {
		return held, nil
	}
	if len(live) == 0 {
		return nil, nil
	}
	return s.saidTargets(ctx, live, args.Words)
}

func removalWords(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}

func (s *ThreadRemoval) liveTargets(workspace string) ([]removalTarget, error) {
	e := s.Threads.Engine
	labels, err := e.SessionLabels(workspace)
	if err != nil {
		return nil, err
	}
	byThread := map[p.ThreadID]core.SessionLabel{}
	for _, l := range labels {
		byThread[p.ThreadID(l.SessionID)] = l
	}
	var out []removalTarget
	for id, group := range s.Threads.catalog().groups {
		if group[0].Request.Workspace != workspace {
			continue
		}
		var first core.Run
		for _, run := range group {
			if run.SessionIndex == 1 {
				first = run
			}
		}
		title, err := core.SessionTitle(e, byThread[id], first)
		if err != nil {
			return nil, err
		}
		out = append(out, removalTarget{runs: group, candidate: runtools.ConversationCandidate{ID: string(id), Title: title,
			Created: group[0].CreatedAt, Turns: len(group)}})
	}
	slices.SortFunc(out, func(a, b removalTarget) int {
		return cmp.Or(b.candidate.Created.Compare(a.candidate.Created), strings.Compare(a.candidate.ID, b.candidate.ID))
	})
	return out, nil
}

func (s *ThreadRemoval) removedTargets(workspace string, now time.Time) []removalTarget {
	var out []removalTarget
	for _, record := range s.Registry.Records() {
		if record.State != removal.Removed || record.Workspace != workspace || !now.Before(record.Until) {
			continue
		}
		until := record.Until
		out = append(out, removalTarget{record: record, candidate: runtools.ConversationCandidate{ID: record.Thread, Title: record.Title,
			Created: record.Created, Turns: record.Turns, Until: &until}})
	}
	return out
}

func (s *ThreadRemoval) saidTargets(ctx context.Context, live []removalTarget, query string) ([]removalTarget, error) {
	top := map[core.RunID]bool{}
	for _, t := range live {
		for _, run := range t.runs {
			top[run.ID] = true
		}
	}
	found, err := core.SearchRuns(ctx, s.Threads.Engine, query, p.ThreadSearchLimit, func(run core.Run) bool { return top[run.ID] }, s.Threads.Recall)
	if err != nil {
		return nil, err
	}
	var out []removalTarget
	for _, m := range core.ConversationsBySession(found.Matches, p.ThreadSearchLimit) {
		if i := slices.IndexFunc(live, func(t removalTarget) bool { return t.candidate.ID == string(m.SessionID) }); i >= 0 {
			out = append(out, live[i])
		}
	}
	return out, nil
}

func (s *ThreadRemoval) liveRefusal(run core.Run, t removalTarget) string {
	id := p.ThreadID(t.candidate.ID)
	if id == p.ThreadID(run.SessionID) || s.Threads.boundElsewhere(id, p.ThreadID(run.SessionID)) {
		return runtools.RemoveInUse
	}
	return s.readRefusal(t)
}

func (s *ThreadRemoval) readRefusal(t removalTarget) string {
	id := p.ThreadID(t.candidate.ID)
	own := map[core.RunID]bool{}
	for _, r := range t.runs {
		own[r.ID] = true
	}
	cat := s.Threads.catalog()
	for other, group := range cat.groups {
		if other != id && group[0].Request.Fork != nil && own[group[0].Request.Fork.RunID] {
			return runtools.RemoveRead
		}
	}
	for other, r := range cat.empty {
		if other != id && r.fork != nil && own[r.fork.RunID] {
			return runtools.RemoveRead
		}
	}
	for _, record := range s.Registry.Records() {
		if record.State == removal.Removed && slices.ContainsFunc(record.Reads, func(read string) bool { return own[core.RunID(read)] }) {
			return runtools.RemoveRead
		}
	}
	return ""
}

func (s *ThreadRemoval) removedReaders(target removal.Record) string {
	for _, record := range s.Registry.Records() {
		if record.ID == target.ID || record.State != removal.Removed {
			continue
		}
		for _, run := range target.Runs {
			if slices.Contains(record.Reads, run.ID) {
				return runtools.RemoveRead
			}
		}
	}
	return ""
}

func (s *ThreadRemoval) journalPresent(run removal.RunFile) bool {
	_, err := os.Lstat(s.Registry.Journal(run))
	return err == nil
}
