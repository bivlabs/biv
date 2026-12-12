package rpc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

type threadBridge struct {
	view    *View
	ops     *service.Threads
	exports map[p.BlobRef]exportRef
}

type exportRef struct {
	caller, workspace string
	parts             []p.BlobRef
	size              int64
}

func (b *threadBridge) reserve(t p.Thread) error {
	v := b.view
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.err != nil {
		return v.err
	}
	if err := v.publishLocked("thread/updated", p.ThreadUpdated{Change: p.Change{Seq: v.head + 1}, Thread: t}, nil); err != nil {
		return err
	}
	v.index.threads[t.ID] = &t
	return nil
}

func PublishThreadRemoved(v *View, n p.ThreadRemoved, restored *p.Thread) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.err != nil {
		return v.err
	}
	if restored != nil {
		if err := v.publishLocked("thread/updated", p.ThreadUpdated{Change: p.Change{Seq: v.head + 1}, Thread: *restored}, nil); err != nil {
			return err
		}
		v.index.threads[restored.ID] = restored
	} else {
		delete(v.index.threads, n.Thread)
		delete(v.index.first, n.Thread)
		delete(v.index.latest, n.Thread)
	}
	recordThreadRemovalLocked(v, n)
	n.Change = p.Change{Seq: v.head + 1}
	return v.publishLocked("thread/removed", n, nil)
}

func RegisterThreadLeave(s *Server, v *View, r *service.ThreadRemoval) error {
	if err := s.Register("thread/leave", method(r.Leave)); err != nil {
		return err
	}
	r.PublishLeave = func(id p.ThreadID, on bool) error { return publishThreadLeave(v, id, on) }
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, id := range r.Leaving() {
		if t := v.index.threads[id]; t != nil {
			t.RemoveOnLeave = true
		}
	}
	v.settled = r.Settled
	return nil
}

func publishThreadLeave(v *View, id p.ThreadID, on bool) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.err != nil {
		return v.err
	}
	t := v.index.threads[id]
	if t == nil {
		return nil
	}
	t.RemoveOnLeave = on
	return v.publishLocked("thread/updated", p.ThreadUpdated{Change: p.Change{Seq: v.head + 1}, Thread: *t}, nil)
}

func RecordThreadRemovals(v *View, removals []p.ThreadRemoved) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, n := range removals {
		recordThreadRemovalLocked(v, n)
	}
}

func recordThreadRemovalLocked(v *View, n p.ThreadRemoved) {
	n.Change = p.Change{}
	if n.State == p.ThreadRemovedRestored {
		delete(v.index.removed, n.Thread)
	} else {
		v.index.removed[n.Thread] = n
	}
}

func (b *threadBridge) fence(c service.ThreadCut) ([]p.BlobRef, error) {
	v := b.view
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.err != nil {
		return nil, v.err
	}
	if v.rebuilding != nil {
		return nil, core.ErrConflict
	}
	refs := make([]p.BlobRef, 0, len(c.Runs))
	for _, r := range c.Runs {
		refs = append(refs, v.put(p.TurnID(r.ID), ""))
	}
	return refs, nil
}

func (b *threadBridge) checkLocked(refs []p.BlobRef) error {
	if b.view.err != nil {
		return b.view.err
	}
	for _, r := range refs {
		if _, ok := b.view.blobs[r]; !ok {
			return core.ErrConflict
		}
	}
	return nil
}

func (b *threadBridge) read(ctx context.Context, who control.Principal, q p.ThreadReadParams) (p.ThreadReadResult, error) {
	cut, err := b.ops.Cut(ctx, who, q.Thread)
	if err != nil {
		return p.ThreadReadResult{}, err
	}
	refs, err := b.fence(cut)
	if err != nil {
		return p.ThreadReadResult{}, err
	}
	r, err := b.ops.Read(ctx, who, q, cut)
	if err != nil {
		return r, err
	}
	v := b.view
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := b.checkLocked(refs); err != nil {
		return r, err
	}
	for ti := range r.Turns {
		for i, item := range r.Turns[ti].Items {
			r.Turns[ti].Items[i] = v.fitItem(item)
		}
	}
	return r, nil
}

func (b *threadBridge) export(ctx context.Context, who control.Principal, q p.ThreadExportParams) (p.ThreadExportResult, error) {
	var out p.ThreadExportResult
	if q.Format != "" && q.Format != p.ExportReadable {
		return out, fmt.Errorf("%w: unknown export format", core.ErrInvalid)
	}
	cut, err := b.ops.Cut(ctx, who, q.Thread)
	if err != nil {
		return out, err
	}
	refs, err := b.fence(cut)
	if err != nil {
		return out, err
	}
	caller := access.Caller(who)
	var parts []string
	if q.Format == p.ExportReadable {
		var masked p.ExportMasked
		parts, masked, err = service.ExportReadable(ctx, b.ops, who, cut)
		out.Masked = &masked
	} else {
		parts, err = b.ops.Export(ctx, who, cut)
	}
	if err != nil {
		return p.ThreadExportResult{}, err
	}
	digests := make([][32]byte, len(parts))
	for i, data := range parts {
		digests[i] = sha256.Sum256([]byte(data))
	}
	v := b.view
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := b.checkLocked(refs); err != nil {
		return out, err
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	x := exportRef{caller: caller, workspace: cut.Workspace}
	for i, data := range parts {
		ref := p.BlobRef("part:" + string(cut.Runs[i].ID) + ":" + fmt.Sprintf("%x", digests[i]))
		v.blobs[ref] = viewBlob{run: p.TurnID(cut.Runs[i].ID), data: data}
		x.parts = append(x.parts, ref)
		x.size += int64(len(data))
	}
	out.Blob = p.BlobRef("blob:export:" + rand.Text())
	b.exports[out.Blob] = x
	return out, nil
}

func (b *threadBridge) blob(next Handler) Handler {
	return func(ctx context.Context, who control.Principal, raw json.RawMessage) (json.RawMessage, *p.Error) {
		var q p.BlobReadParams
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, badParams("Invalid blob reference.")
		}
		if !strings.HasPrefix(string(q.Blob), "blob:") {
			return nil, viewFault(p.ErrNotFound, "This content is no longer available.")
		}
		if !who.OwnerScope() || !access.Grant(who, "read") {
			return nil, viewDenied()
		}
		v := b.view
		v.mu.Lock()
		if !strings.HasPrefix(string(q.Blob), "blob:export:") {
			part, ok := v.blobs[q.Blob]
			v.mu.Unlock()
			if !ok {
				return nil, viewFault(p.ErrNotFound, "This content is no longer available.")
			}
			if b.ops.RunReference(who, core.RunID(part.run)) != nil {
				return nil, viewDenied()
			}
			return next(ctx, who, raw)
		}
		x, ok := b.exports[q.Blob]
		var parts []viewBlob
		if ok {
			for _, ref := range x.parts {
				part, live := v.blobs[ref]
				if !live {
					delete(b.exports, q.Blob)
					ok = false
					break
				}
				parts = append(parts, part)
			}
		}
		v.mu.Unlock()
		if !ok || x.caller != access.Caller(who) || !access.Workspace(who, x.workspace) {
			return nil, viewFault(p.ErrNotFound, "This export is no longer available.")
		}
		for _, part := range parts {
			if err := b.ops.RunReference(who, core.RunID(part.run)); err != nil {
				return nil, viewDenied()
			}
		}
		if q.Offset < 0 || q.Offset > x.size || q.Length < 0 || q.Length > 256<<10 {
			return nil, badParams("Invalid export range.")
		}
		if q.Length == 0 {
			q.Length = 64 << 10
		}
		offset := q.Offset
		data := make([]byte, 0, min(int64(q.Length), x.size-offset))
		for _, part := range parts {
			size := int64(len(part.data))
			if offset >= size {
				offset -= size
				continue
			}
			n := min(int64(cap(data)-len(data)), size-offset)
			data = append(data, part.data[offset:offset+n]...)
			offset = 0
			if len(data) == cap(data) {
				break
			}
		}
		result, err := json.Marshal(p.BlobReadResult{Size: x.size, EOF: q.Offset+int64(len(data)) == x.size, Data: data})
		if err != nil {
			return nil, threadFault(err)
		}
		return result, nil
	}
}
