package service

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	p "github.com/bivlabs/biv/core/protocol"
	"reflect"
	"slices"
	"strings"
	"time"
)

type eraseEventRef struct {
	run core.RunID
	seq uint64
}

type memoryErasePlan struct {
	scope   string
	prior   map[eraseEventRef][]string
	subject control.EffectSubject
	chunks  []core.EraseScope
	keys    []memory.Key
}

func wireKeys(keys []memory.Key) []p.MemoryControlKey {
	out := make([]p.MemoryControlKey, 0, len(keys))
	for _, k := range keys {
		out = append(out, p.MemoryControlKey{Scope: k.Scope, ID: k.ID})
	}
	return out
}
func eraseInventory(ctx context.Context, e *core.Engine, r core.Run, scope string) ([]memory.Key, []memory.Key, error) {
	q := scopeQuery(e, r, scope)
	q.IncludeInactive, q.IncludeRetracted, q.IncludeSetAside = true, true, true
	snap, err := e.SearchMemory(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	var keys, unsupported []memory.Key
	for _, v := range snap.Entries {
		if !v.Erased && v.Metadata.Typed() {
			keys = append(keys, v.Key)
		} else if !v.Erased {
			unsupported = append(unsupported, v.Key)
		}
	}
	slices.SortFunc(keys, func(a, b memory.Key) int {
		if a.Scope != b.Scope {
			return strings.Compare(a.Scope, b.Scope)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return keys, unsupported, nil
}
func settleMemoryTurn(ctx context.Context, e *core.Engine, r core.Run) error {
	if r.State != core.Running {
		return nil
	}
	if err := e.Cancel(r.ID); err != nil {
		return err
	}
	for {
		current, changed, err := e.Status(r.ID)
		if err != nil || current.State != core.Running {
			return err
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
func (m MemoryControl) Preview(ctx context.Context, who control.Principal, q p.MemoryControlRef) (p.MemoryErasePreview, error) {
	var out p.MemoryErasePreview
	r, b, err := m.target(ctx, who, q, "write")
	if err != nil {
		return out, err
	}
	if r.Request.OwnerInput == nil {
		return out, control.ErrForbidden
	}
	s := m.Threads
	if err = settleMemoryTurn(ctx, s.Engine, r); err != nil {
		return out, err
	}
	keys, unsupported, err := eraseInventory(ctx, s.Engine, r, q.Scope)
	if err != nil {
		return out, err
	}
	if len(keys) == 0 {
		return out, core.ErrNotFound
	}
	out.Unsupported = wireKeys(unsupported)
	plan := &memoryErasePlan{keys: keys, scope: q.Scope, prior: map[eraseEventRef][]string{}}
	affected := map[memory.Key]bool{}
	unreachable := map[core.ErasureLeft]bool{}
	out.Keys = wireKeys(keys)
	out.ExpiresAt = time.Now().UTC().Add(core.EraseTokenLifetime)
	var digests []string
	for batch := range slices.Chunk(keys, 16) {
		cut, err := s.Engine.EraseScope(ctx, core.EraseRequest{Records: batch})
		if err != nil {
			return out, err
		}
		if len(cut.BlockedBy) > 0 {
			return out, core.ErrConflict
		}
		if cut.ExpiresAt.Before(out.ExpiresAt) {
			out.ExpiresAt = *cut.ExpiresAt
		}
		plan.chunks = append(plan.chunks, cut)
		digests = append(digests, cut.SHA256)
		for _, ev := range cut.Events {
			key := eraseEventRef{ev.RunID, ev.Sequence}
			if _, ok := plan.prior[key]; ok {
				continue
			}
			_, row, err := s.Engine.Event(ev.RunID, ev.Sequence)
			if err != nil {
				return out, err
			}
			plan.prior[key] = nil
			if row.Redaction != nil {
				plan.prior[key] = slices.Clone(row.Redaction.Erasures)
			}
		}
		for _, key := range cut.Affected {
			affected[key] = true
		}
		for _, v := range cut.Left {
			unreachable[v] = true
		}
	}
	out.Events, out.Affected, out.Unreachable = len(plan.prior), len(affected), len(unreachable)
	raw, err := json.Marshal([]any{r.ID, keys, digests, out.ExpiresAt, rand.Text()})
	if err != nil {
		return out, err
	}
	out.SHA256 = hash(raw)
	plan.subject = control.EffectSubject{Task: r.Request.ClientID, Workspace: r.Request.Workspace, Run: string(r.ID), ID: "memory-erase", Digest: out.SHA256, Decision: "approve", Deadline: out.ExpiresAt}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.erases == nil {
		s.erases = map[*control.Pairing]*memoryErasePlan{}
	}
	now := time.Now()
	for k, old := range s.erases {
		if !now.Before(old.subject.Deadline) {
			delete(s.erases, k)
		}
	}
	if s.erases[b] == nil && len(s.erases) >= 256 {
		return p.MemoryErasePreview{}, core.ErrConflict
	}
	s.erases[b] = plan
	return out, nil
}
func (m MemoryControl) Confirm(ctx context.Context, who control.Principal, q p.MemoryEraseConfirmation) (p.MemoryEraseOutcome, error) {
	var out p.MemoryEraseOutcome
	s := m.Threads
	c := connectionFor(ctx, who)
	if c == nil || !c.canPair || !who.HasGrant(control.ManageGrant) {
		return out, control.ErrForbidden
	}
	c.mu.RLock()
	b := c.pairing
	c.mu.RUnlock()
	s.mu.Lock()
	plan := s.erases[b]
	s.mu.Unlock()
	if plan == nil || plan.subject.Digest != q.SHA256 || !time.Now().Before(plan.subject.Deadline) {
		return out, core.ErrConflict
	}
	permit, err := b.Bind(who, plan.subject)
	if err != nil {
		return out, err
	}
	s.mu.Lock()
	if s.erases[b] != plan {
		s.mu.Unlock()
		return out, core.ErrConflict
	}
	delete(s.erases, b)
	s.mu.Unlock()
	out.Erased = []p.MemoryControlKey{}
	out.Remaining = wireKeys(plan.keys)
	approved := map[string]bool{}
	for n, cut := range plan.chunks {
		start := len(out.Erased)
		batch := plan.keys[start : start+len(cut.Records)]
		requestID := rand.Text()
		err = permit.EraseChunk(ctx, plan.subject, func(ctx context.Context) error {
			r, _, err := s.Engine.Status(core.RunID(plan.subject.Run))
			if err != nil {
				return err
			}
			keys, _, err := eraseInventory(ctx, s.Engine, r, plan.scope)
			if err != nil {
				return err
			}
			if !slices.Equal(keys, plan.keys[start:]) {
				return core.ErrConflict
			}
			for _, pending := range plan.chunks[n:] {
				for _, record := range pending.Records {
					current, err := s.Engine.Memory.Get(record.Key)
					if err != nil {
						return err
					}
					if len(record.Revisions) == 0 || current.Revision != record.Revisions[len(record.Revisions)-1] {
						return core.ErrConflict
					}
				}
			}
			for i, rec := range cut.Records {
				if batch[i] != rec.Key {
					return core.ErrConflict
				}
			}
			live, err := s.Engine.EraseScope(ctx, core.EraseRequest{Records: batch})
			if err != nil {
				return err
			}
			if live.SHA256 != cut.SHA256 && !remainingImpact(s.Engine, cut, live, approved, plan.prior) {
				return core.ErrConflict
			}
			token, err := core.BoundEraseToken(ctx, s.Engine, live, permit, plan.subject)
			if err != nil {
				return err
			}
			_, err = s.Engine.Erase(ctx, core.EraseRequest{Records: batch, Token: token, RequestID: requestID, OwnerInput: &core.OwnerInput{}})
			return err
		})
		if err != nil {
			out.Stopped = "unconfirmed"
			if errors.Is(err, core.ErrConflict) {
				out.Stopped = "scope_changed"
			} else if errors.Is(err, control.ErrForbidden) || errors.Is(err, control.ErrExpired) || errors.Is(err, context.DeadlineExceeded) {
				out.Stopped = "expired"
			}
			return out, nil
		}
		approved[requestID] = true
		out.Erased = append(out.Erased, wireKeys(batch)...)
		out.Remaining = out.Remaining[len(batch):]
		if s.afterEraseChunk != nil {
			s.afterEraseChunk(n + 1)
		}
	}
	return out, nil
}

func remainingImpact(e *core.Engine, original, now core.EraseScope, ours map[string]bool, prior map[eraseEventRef][]string) bool {
	if len(ours) == 0 || len(now.BlockedBy) != 0 || !reflect.DeepEqual(original.Records, now.Records) {
		return false
	}
	for _, k := range now.Affected {
		if !slices.Contains(original.Affected, k) {
			return false
		}
	}
	for _, v := range now.Left {
		if !slices.Contains(original.Left, v) {
			return false
		}
	}
	for _, ev := range now.Events {
		i := slices.IndexFunc(original.Events, func(o core.ErasedEvent) bool { return o.RunID == ev.RunID && o.Sequence == ev.Sequence })
		if i < 0 {
			return false
		}
		before := original.Events[i]
		for _, f := range ev.Fields {
			if !slices.ContainsFunc(before.Fields, func(x core.ErasedRange) bool { return x.Path == f.Path && x.Start <= f.Start && x.End >= f.End }) {
				return false
			}
		}
	}
	for _, before := range original.Events {
		i := slices.IndexFunc(now.Events, func(ev core.ErasedEvent) bool { return ev.RunID == before.RunID && ev.Sequence == before.Sequence })
		if i >= 0 && now.Events[i].SHA256 == before.SHA256 {
			continue
		}
		_, row, err := e.Event(before.RunID, before.Sequence)
		if err != nil || row.Redaction == nil {
			return false
		}
		base := prior[eraseEventRef{before.RunID, before.Sequence}]
		ids := row.Redaction.Erasures
		if len(ids) <= len(base) || !slices.Equal(ids[:len(base)], base) {
			return false
		}
		for _, id := range ids[len(base):] {
			if !ours[id] {
				return false
			}
		}
	}
	return true
}
