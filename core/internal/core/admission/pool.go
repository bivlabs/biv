package admission

import (
	"context"
	"sort"
	"sync"
	"time"
)

type Pool struct {
	mu         sync.Mutex
	limits     Limits
	closed     bool
	nextSlot   uint64
	sequence   uint64
	active     map[uint64]*request
	workspaces []*workspace
	waiting    int
	recent     []Event
	changed    chan struct{}
}

type request struct {
	entry     Entry
	ctx       context.Context
	ready     chan struct{}
	err       error
	handedOff bool
}

type workspace struct {
	name     string
	pending  []*request
	bypasses int
}

func New(limits Limits) *Pool {
	if limits.Total <= 0 || limits.PerWorkspace <= 0 ||
		limits.PerWorkspace > limits.Total || limits.QueueTotal < 0 ||
		limits.QueuePerWorkspace < 0 || limits.QueuePerWorkspace > limits.QueueTotal {
		panic("invalid admission limits")
	}
	return &Pool{
		limits: limits, active: make(map[uint64]*request),
		changed: make(chan struct{}),
	}
}

func (p *Pool) Acquire(ctx context.Context, owner Owner) (func(), error) {
	p.mu.Lock()
	if err := ctx.Err(); err != nil {
		p.mu.Unlock()
		return nil, err
	}
	if p.closed {
		p.mu.Unlock()
		return nil, ErrClosed
	}
	p.dispatch()
	reason := p.reason(owner)
	var bucket *workspace
	for _, candidate := range p.workspaces {
		if candidate.name == owner.Workspace {
			bucket = candidate
			break
		}
	}
	if reason != "" && (p.waiting >= p.limits.QueueTotal ||
		p.limits.QueuePerWorkspace == 0 ||
		(bucket != nil && len(bucket.pending) >= p.limits.QueuePerWorkspace)) {
		p.mu.Unlock()
		return nil, ErrQueueFull
	}
	p.nextSlot++
	r := &request{
		entry: Entry{Owner: owner, SlotID: p.nextSlot, QueuedAt: time.Now(), Reason: reason},
		ctx:   ctx, ready: make(chan struct{}),
	}
	if reason == "" {
		p.grant(r)
	} else {
		if bucket == nil {
			bucket = &workspace{name: owner.Workspace}
			p.workspaces = append(p.workspaces, bucket)
		}
		bucket.pending = append(bucket.pending, r)
		p.waiting++
		p.record("queued", r.entry)
	}
	p.mu.Unlock()

	select {
	case <-r.ready:
	case <-ctx.Done():
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if r.err != nil {
		return nil, r.err
	}
	if err := ctx.Err(); err != nil {
		p.cancel(r, err)
		p.dispatch()
		return nil, err
	}
	r.handedOff = true
	return sync.OnceFunc(func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.active, r.entry.SlotID)
		p.record("released", r.entry)
		p.dispatch()
	}), nil
}

func (p *Pool) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	p.notify()
	pending := make([]*request, 0, p.waiting+len(p.active))
	for _, bucket := range p.workspaces {
		pending = append(pending, bucket.pending...)
	}
	for _, r := range p.active {
		if !r.handedOff {
			pending = append(pending, r)
		}
	}
	sort.Slice(pending, func(i, j int) bool { return pending[i].entry.SlotID < pending[j].entry.SlotID })
	for _, r := range pending {
		p.cancel(r, ErrClosed)
	}
}

func (p *Pool) Drain(ctx context.Context) error {
	for {
		p.mu.Lock()
		empty := len(p.active) == 0 && p.waiting == 0
		changed := p.changed
		p.mu.Unlock()
		if empty {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

func (p *Pool) grant(r *request) {
	now := time.Now()
	r.entry.GrantedAt = &now
	r.entry.Reason = ""
	p.active[r.entry.SlotID] = r
	p.record("acquired", r.entry)
	close(r.ready)
}

func (p *Pool) cancel(r *request, err error) {
	r.err = err
	if r.entry.GrantedAt != nil {
		delete(p.active, r.entry.SlotID)
	} else {
		p.removeWaiting(r)
		close(r.ready)
	}
	p.record("cancelled", r.entry)
}

func (p *Pool) removeWaiting(r *request) {
	for i, bucket := range p.workspaces {
		for j, pending := range bucket.pending {
			if pending != r {
				continue
			}
			bucket.pending = append(bucket.pending[:j], bucket.pending[j+1:]...)
			p.waiting--
			if len(bucket.pending) == 0 {
				p.workspaces = append(p.workspaces[:i], p.workspaces[i+1:]...)
			}
			return
		}
	}
}
