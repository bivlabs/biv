package service

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

type cursor struct {
	Scope, After string
	Created      time.Time
}

func (s *Threads) pageToken(c cursor) string {
	data, _ := json.Marshal(c)
	mac := hmac.New(sha256.New, []byte(s.salt))
	mac.Write(data)
	return base64.RawURLEncoding.EncodeToString(append(mac.Sum(nil), data...))
}

func (s *Threads) page(who control.Principal, method, filter, token string, limit int) (cursor, int, error) {
	scopeBytes, _ := json.Marshal([3]string{access.Caller(who), method, filter})
	scope := hash(scopeBytes)
	c := cursor{Scope: scope}
	if limit < 0 || limit > 100 {
		return c, 0, core.ErrInvalid
	}
	if limit == 0 {
		limit = 50
	}
	if token != "" {
		b, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || len(b) <= 32 {
			return c, 0, core.ErrInvalid
		}
		mac := hmac.New(sha256.New, []byte(s.salt))
		mac.Write(b[32:])
		if !hmac.Equal(mac.Sum(nil), b[:32]) || json.Unmarshal(b[32:], &c) != nil || c.Scope != scope {
			return c, 0, core.ErrInvalid
		}
	}
	return c, limit, nil
}

type threadLabels map[string]map[p.ThreadID]core.SessionLabel

func (s *Threads) lastState(ctx context.Context, id p.ThreadID, runs []core.Run) (p.TurnState, error) {
	if len(runs) == 0 || p.ThreadID(runs[len(runs)-1].SessionID) != id {
		return "", nil
	}
	r := runs[len(runs)-1]
	if r.State != core.Running {
		return present.HeaderState(r.State), nil
	}
	t, err := s.projectTurn(ctx, r.ID, r.Sequence, present.LiveLanguage(r, s.Lang))
	return t.Turn.State, err
}

func (s *Threads) summary(id p.ThreadID, runs []core.Run, cat catalog, labels threadLabels) (p.Thread, error) {
	r, ok := cat.empty[id]
	var t p.Thread
	if ok {
		t = r.thread()
	}
	var first core.Run
	for _, run := range runs {
		if p.ThreadID(run.SessionID) != id {
			continue
		}
		if run.SessionIndex == 1 && run.ParentRunID == "" && run.Depth == 0 {
			first = run
		}
		if t.ID == "" {
			t = p.Thread{ID: id, Workspace: run.Request.Workspace, CreatedAt: run.CreatedAt}
			_, admission, err := s.Engine.Event(run.ID, 1)
			if err != nil {
				return t, err
			}
			if admission.Mutation != nil && admission.Mutation.Reservation != nil {
				t.CreatedAt = admission.Mutation.Reservation.CreatedAt
			}
		}
		t.Turns++
		if run.UpdatedAt.After(t.UpdatedAt) {
			t.UpdatedAt = run.UpdatedAt
		}
	}
	if t.ID == "" {
		return t, core.ErrNotFound
	}
	t.Name, t.Origin = first.Name, first.Origin
	if t.Turns > 0 {
		ws, ok := labels[t.Workspace]
		if !ok {
			ls, err := s.Engine.SessionLabels(t.Workspace)
			if err != nil {
				return t, err
			}
			ws = make(map[p.ThreadID]core.SessionLabel, len(ls))
			for _, l := range ls {
				ws[p.ThreadID(l.SessionID)] = l
			}
			labels[t.Workspace] = ws
		}
		label := ws[id]
		var err error
		if t.Title, err = core.SessionTitle(s.Engine, label, first); err != nil {
			return t, err
		}
		if label.Record != nil && label.Record.Time.After(t.UpdatedAt) {
			t.UpdatedAt = label.Record.Time
		}
	}
	return t, nil
}

func (s *Threads) List(ctx context.Context, who control.Principal, q p.ThreadListParams) (p.ThreadListResult, error) {
	out := p.ThreadListResult{Threads: []p.Thread{}}
	if err := require(who, "read"); err != nil {
		return out, err
	}
	if q.Workspace != "" && !access.Workspace(who, q.Workspace) {
		return out, control.ErrForbidden
	}
	named, err := runNamesFrom(&p.TurnOptions{Name: q.Name, Origin: q.Origin})
	if err != nil {
		return out, err
	}
	scope := q.Workspace
	if named != (runNames{}) {
		data, _ := json.Marshal([3]string{q.Workspace, q.Name, q.Origin})
		scope = string(data)
	}
	c, n, err := s.page(who, "list", scope, q.Cursor, q.Limit)
	if err != nil {
		return out, err
	}
	ids := map[p.ThreadID]bool{}
	cat := s.catalog()
	labels := threadLabels{}
	for id, r := range cat.empty {
		if q.Workspace == "" || r.workspace == q.Workspace {
			ids[id] = true
		}
	}
	for id, group := range cat.groups {
		if q.Workspace == "" || group[0].Request.Workspace == q.Workspace {
			ids[id] = true
		}
	}
	var indexed map[p.ThreadID]p.Thread
	if s.Index != nil {
		indexed = s.indexedThreads(ctx, cat, q.Workspace)
	}
	for id := range ids {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		runs, err := s.lineage(ctx, who, cat, id)
		if errors.Is(err, control.ErrForbidden) {
			continue
		}
		if err != nil {
			return out, err
		}
		t, found := indexed[id]
		if !found {
			t, err = s.summary(id, runs, cat, labels)
			if err == nil {
				t.LastState, err = s.lastState(ctx, id, runs)
			}
			if err != nil {
				return out, err
			}
		}
		if named.Name != "" && t.Name != named.Name || named.Origin != "" && t.Origin != named.Origin {
			continue
		}
		if c.After != "" && (t.CreatedAt.After(c.Created) || t.CreatedAt.Equal(c.Created) && string(id) >= c.After) {
			continue
		}
		out.Threads = append(out.Threads, t)
	}
	slices.SortFunc(out.Threads, func(a, b p.Thread) int { return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(b.ID, a.ID)) })
	if len(out.Threads) > n {
		out.Threads = out.Threads[:n]
		last := out.Threads[n-1]
		c.Created, c.After = last.CreatedAt, string(last.ID)
		out.Next = s.pageToken(c)
	}
	return out, nil
}

func (s *Threads) indexedThreads(ctx context.Context, cat catalog, workspace string) map[p.ThreadID]p.Thread {
	runs := make([]core.Run, 0, len(cat.runs))
	for _, r := range cat.runs {
		if workspace == "" || workspace == r.Request.Workspace {
			runs = append(runs, r)
		}
	}
	rows, ok := s.Index.ListThreads(ctx, runs, workspace)
	if !ok {
		return nil
	}
	out := make(map[p.ThreadID]p.Thread, len(rows))
	for _, row := range rows {
		id := p.ThreadID(row.ThreadID)
		group := cat.groups[id]
		if len(group) == 0 || row.RootRun != string(group[0].ID) || row.TurnCount != int64(len(group)) {
			return nil
		}
		t := p.Thread{ID: id, Workspace: row.Workspace, CreatedAt: time.Unix(0, row.CreatedNS).UTC(), UpdatedAt: time.Unix(0, row.UpdatedNS).UTC(), Title: row.Title, Turns: int(row.TurnCount)}
		t.Name, t.Origin = group[0].Name, group[0].Origin
		t.LastState = p.TurnState(row.LastState)
		if r, ok := cat.empty[id]; ok {
			t.CreatedAt = r.origin.CreatedAt
			if t.CreatedAt.After(t.UpdatedAt) {
				t.UpdatedAt = t.CreatedAt
			}
		}
		out[id] = t
	}
	for _, r := range runs {
		if _, ok := out[p.ThreadID(r.SessionID)]; !ok {
			return nil
		}
	}
	return out
}

func (s *Threads) prefix(ctx context.Context, id core.RunID, cut uint64) ([]core.Event, error) {
	var out []core.Event
	for pos := uint64(0); pos < cut; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		_, batch, _, err := s.Engine.EventBatch(id, pos)
		if err != nil {
			return nil, err
		}
		if len(batch) == 0 {
			return nil, core.ErrConflict
		}
		for _, e := range batch {
			if e.Sequence > cut {
				break
			}
			out = append(out, e)
			pos = e.Sequence
		}
	}
	return out, nil
}

func (s *Threads) turn(ctx context.Context, id core.RunID, cut uint64) (p.TurnResult, error) {
	run, _, err := s.Engine.Status(id)
	if err != nil {
		return p.TurnResult{}, err
	}
	return s.projectTurn(ctx, id, cut, present.LiveLanguage(run, s.Lang))
}

func (s *Threads) projectTurn(ctx context.Context, id core.RunID, cut uint64, lang present.Lang) (p.TurnResult, error) {
	events, err := s.prefix(ctx, id, cut)
	if err != nil {
		return p.TurnResult{}, err
	}
	zone := time.Local
	if s.SubscriptionZone != nil {
		zone = s.SubscriptionZone()
	}
	var resolve func(p.Item, core.Event) string
	if len(events) > 0 && events[0].Run != nil {
		resolve = s.PreviewKind(ctx, *events[0].Run)
	}
	t, _, _ := present.ConvertWithPreview(lang, events, core.ToolItemKindLookup(s.Engine), zone, resolve)
	if zone == nil {
		t.Provider = ""
	}
	return p.TurnResult{Turn: t}, nil
}

func (s *Threads) Read(ctx context.Context, who control.Principal, q p.ThreadReadParams, cut ThreadCut) (p.ThreadReadResult, error) {
	out := p.ThreadReadResult{Turns: []p.Turn{}}
	if err := require(who, "read"); err != nil {
		return out, err
	}
	c, n, err := s.page(who, "read", string(q.Thread), q.Cursor, q.Limit)
	if err != nil {
		return out, err
	}
	if err := readableCut(s, who, q.Thread, cut); err != nil {
		return out, err
	}
	adoptAttended(ctx, s, who, q.Thread, "")
	runs := cut.Runs
	cat := catalog{}
	if cut.empty {
		cat.empty = map[p.ThreadID]reservation{q.Thread: cut.reservation}
	}
	out.Thread, err = s.summary(q.Thread, runs, cat, threadLabels{})
	if err != nil {
		return out, err
	}
	i := len(runs) - 1
	if c.After != "" {
		for i >= 0 && string(runs[i].ID) != c.After {
			i--
		}
		if i < 0 {
			return out, core.ErrInvalid
		}
		i--
	}
	var historyLang present.Lang
	var loaded bool
	for ; i >= 0; i-- {
		r := runs[i]
		if len(out.Turns) == n {
			c.After = string(out.Turns[n-1].ID)
			out.Next = s.pageToken(c)
			break
		}
		selected := s.Lang
		if r.State == core.Running {
			selected = present.LiveLanguage(r, selected)
		} else if r.Request.Loop.Version == 1 && s.Language != nil {
			if !loaded {
				value, err := s.Language.Current(ctx)
				if err != nil {
					return out, err
				}
				historyLang, loaded = present.Lang(value), true
			}
			selected = historyLang
		}
		t, err := s.projectTurn(ctx, r.ID, r.Sequence, selected)
		if err != nil {
			return out, err
		}
		out.Turns = append(out.Turns, t.Turn)
	}
	if out.Thread.Turns != 0 {
		if q.Cursor == "" {
			out.Thread.LastState = out.Turns[0].State
		} else {
			out.Thread.LastState, err = s.lastState(ctx, q.Thread, runs)
		}
	}
	if err == nil {
		out.Thread.RemoveOnLeave = leaveHold(ctx, who, s, q.Thread)
	}
	return out, err
}
