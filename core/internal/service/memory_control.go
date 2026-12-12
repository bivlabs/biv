package service

import (
	"context"
	"fmt"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

type MemoryControl struct{ Threads *Threads }

func (m MemoryControl) target(ctx context.Context, who control.Principal, q p.MemoryControlRef, action string) (core.Run, *control.Pairing, error) {
	var zero core.Run
	c := connectionFor(ctx, who)
	if c == nil || !c.canPair || !who.HasGrant("read") {
		return zero, nil, control.ErrForbidden
	}
	run, _, err := m.Threads.Engine.Status(core.RunID(q.Turn))
	if err != nil {
		return zero, nil, err
	}
	ws := run.Request.Workspace
	adoptAttended(ctx, m.Threads, who, p.ThreadID(run.SessionID), "")
	c.mu.RLock()
	b := c.pairing
	bound := c.threads[p.ThreadID(run.SessionID)]
	c.mu.RUnlock()
	if !bound || !b.Live(c.client, ws) || run.Attendance != p.Attended || run.ParentRunID != "" || run.Request.ClientID != c.client || run.Request.Loop.Version != 1 || (q.Scope != "workspace" && q.Scope != "user" && q.Scope != "all") || (run.Request.MemoryScope != q.Scope && run.Request.MemoryScope != "all") || !access.Memory(who, q.Scope, ws, action) {
		return zero, nil, control.ErrForbidden
	}
	return run, b, nil
}
func note(e memory.Entry) p.MemoryControlNote {
	return p.MemoryControlNote{MemoryControlKey: p.MemoryControlKey{Scope: e.Scope, ID: e.ID}, Revision: e.Revision, Content: e.Content, Forgotten: e.Retracted && e.Metadata != nil && e.Metadata.Forgotten}
}

func scopeQuery(e *core.Engine, r core.Run, scope string) memory.Query {
	q := memory.Query{Scope: scope}
	if scope != "user" {
		q.Workspace = r.Request.Workspace
		q.Project = core.MemoryProject(e, q.Workspace)
	}
	return q
}
func (m MemoryControl) List(ctx context.Context, who control.Principal, q p.MemoryControlRef) (p.MemoryControlList, error) {
	out := p.MemoryControlList{Notes: []p.MemoryControlNote{}}
	r, _, err := m.target(ctx, who, q, "read")
	if err != nil {
		return out, err
	}
	snap, err := m.Threads.Engine.SearchMemory(ctx, scopeQuery(m.Threads.Engine, r, q.Scope))
	if err != nil {
		return out, err
	}
	for _, entry := range snap.Entries {
		out.Notes = append(out.Notes, note(entry))
	}
	return out, nil
}
func (m MemoryControl) change(ctx context.Context, who control.Principal, q p.MemoryControlChange, correct bool) (p.MemoryControlNote, error) {
	if q.Scope == "all" || correct != (q.ExpectedRevision != 0) {
		return p.MemoryControlNote{}, core.ErrInvalid
	}
	r, b, err := m.target(ctx, who, q.MemoryControlRef, "write")
	if err != nil {
		return p.MemoryControlNote{}, err
	}
	e, err := core.DecidePreference(ctx, m.Threads.Engine, b, r, q)
	return note(e), err
}
func (m MemoryControl) Save(ctx context.Context, who control.Principal, q p.MemoryControlChange) (p.MemoryControlNote, error) {
	return m.change(ctx, who, q, false)
}
func (m MemoryControl) Correct(ctx context.Context, who control.Principal, q p.MemoryControlChange) (p.MemoryControlNote, error) {
	return m.change(ctx, who, q, true)
}
func (m MemoryControl) Forget(ctx context.Context, who control.Principal, q p.MemoryControlForget) (p.MemoryControlNote, error) {
	return m.forget(ctx, who, q, false)
}

func (m MemoryControl) Restore(ctx context.Context, who control.Principal, q p.MemoryControlForget) (p.MemoryControlNote, error) {
	return m.forget(ctx, who, q, true)
}

func (m MemoryControl) forget(ctx context.Context, who control.Principal, q p.MemoryControlForget, restore bool) (p.MemoryControlNote, error) {
	r, b, err := m.target(ctx, who, q.MemoryControlRef, "write")
	if err != nil {
		return p.MemoryControlNote{}, err
	}
	if q.Scope == "all" || r.Request.OwnerInput == nil || q.ExpectedRevision == 0 {
		return p.MemoryControlNote{}, control.ErrForbidden
	}
	key := noteKey(m.Threads.Engine, r, q)
	seed := q.Scope + ":" + q.ID + ":" + fmt.Sprint(q.ExpectedRevision)
	if restore {
		seed = "restore:" + seed
	}
	req := core.ForgetRequest{Key: key, ExpectedRevision: q.ExpectedRevision, Restore: restore, RequestID: hash([]byte(string(r.ID) + ":" + seed)), NotifyRunID: r.ID}
	if restore {
		if err := restorable(m.Threads.Engine, key, req.RequestID); err != nil {
			return p.MemoryControlNote{}, err
		}
	}
	out, err := core.ForgetPaired(ctx, m.Threads.Engine, r, b, req)
	n := note(out.Entry)
	n.Affected = out.Switched
	return n, err
}

func (m MemoryControl) Keep(ctx context.Context, who control.Principal, q p.MemoryControlForget) (p.MemoryControlNote, error) {
	r, b, err := m.target(ctx, who, q.MemoryControlRef, "write")
	if err != nil {
		return p.MemoryControlNote{}, err
	}
	if q.Scope == "all" || r.Request.OwnerInput == nil || q.ExpectedRevision == 0 {
		return p.MemoryControlNote{}, control.ErrForbidden
	}
	seed := "keep:" + q.Scope + ":" + q.ID + ":" + fmt.Sprint(q.ExpectedRevision)
	entry, err := core.KeepPaired(ctx, m.Threads.Engine, r, b, core.KeepRequest{Key: noteKey(m.Threads.Engine, r, q),
		ExpectedRevision: q.ExpectedRevision, RequestID: hash([]byte(string(r.ID) + ":" + seed))})
	return note(entry), err
}

func noteKey(e *core.Engine, r core.Run, q p.MemoryControlForget) memory.Key {
	return core.MemoryProjectKey(e, memory.Key{Scope: q.Scope, Workspace: scopeQuery(e, r, q.Scope).Workspace, ID: q.ID})
}

func restorable(e *core.Engine, key memory.Key, requestID string) error {
	if _, done, err := e.Memory.Committed(memory.Origin{Kind: "owner"}, requestID); err != nil || done {
		return err
	}
	current, err := e.Memory.Get(key)
	if err == nil && (current.Erased || !current.Retracted || current.Metadata == nil || !current.Metadata.Forgotten) {
		return core.ErrConflict
	}
	return err
}
