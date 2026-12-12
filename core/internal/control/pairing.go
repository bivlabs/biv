package control

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"slices"
	"strings"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
)

type Pairing struct {
	task, manager         Principal
	taskLife, managerLife context.Context
	workspace, challenge  string
	expires               time.Time
	review                EffectSubject
}

func (task Principal) BeginPairing(life context.Context, workspace string, review EffectSubject) (*Pairing, string, error) {
	s := task.store
	if s == nil || life.Err() != nil || validWorkspace(workspace, true) != nil {
		return nil, "", ErrForbidden
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := task.entry
	if s.live(t) != nil || !strings.HasPrefix(t.request.RequestID, "setup_") || !ownerScope(t.client) || !slices.Equal(t.client.Grants, setupTaskGrants) {
		return nil, "", ErrForbidden
	}
	for _, m := range s.entries {
		if m.registrationSequence != t.registrationSequence+1 || m.client.ClientName != t.client.ClientName ||
			!m.client.ExpiresAt.Equal(t.client.ExpiresAt) || !strings.HasPrefix(m.request.RequestID, "setup_") ||
			!ownerScope(m.client) || !slices.Equal(m.client.Grants, setupManagementGrants) || s.live(m) != nil {
			continue
		}
		if s.challenges == nil {
			s.challenges = make(map[string]*Pairing)
		}
		for k, b := range s.challenges {
			if b.taskLife.Err() != nil || !time.Now().Before(b.expires) {
				delete(s.challenges, k)
			}
		}
		if len(s.challenges) >= 256 {
			return nil, "", ErrConflict
		}
		b := &Pairing{task: task, manager: Principal{s, m}, taskLife: life, workspace: workspace, review: review, challenge: rand.Text(), expires: time.Now().Add(time.Minute)}
		s.challenges[b.challenge] = b
		return b, b.challenge, nil
	}
	return nil, "", ErrForbidden
}

func (s *Store) AuthenticateDecision(life context.Context, proof string) (Principal, *Pairing, error) {
	parts := strings.Split(proof, ":")
	if len(parts) != 3 || parts[0] != "decision" {
		return Principal{}, nil, ErrUnauthorized
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.challenges[parts[1]]
	if b == nil || !time.Now().Before(b.expires) || b.taskLife.Err() != nil || life.Err() != nil ||
		s.live(b.task.entry) != nil || s.live(b.manager.entry) != nil {
		return Principal{}, nil, ErrForbidden
	}
	want := p.PairingResponse(b.challenge, b.workspace, s.token("client", b.manager.entry.client.ID))
	if !hmac.Equal([]byte(want), []byte(proof)) {
		return Principal{}, nil, ErrForbidden
	}
	delete(s.challenges, b.challenge)
	b.managerLife = life
	b.expires = b.manager.entry.client.ExpiresAt
	return b.manager, b, nil
}

func (b *Pairing) liveLocked(task, workspace string) bool {
	return b.managerLife != nil && b.managerLife.Err() == nil && b.taskLife.Err() == nil &&
		b.task.entry.client.ID == task && b.workspace == workspace && time.Now().Before(b.expires) &&
		b.task.store.live(b.task.entry) == nil && b.task.store.live(b.manager.entry) == nil
}

func (b *Pairing) Live(task, workspace string) bool {
	if b == nil {
		return false
	}
	b.task.store.mu.Lock()
	defer b.task.store.mu.Unlock()
	return b.liveLocked(task, workspace)
}

type EffectSubject struct {
	Task, Workspace, Run, ID, Digest, Decision string
	Sequence                                   uint64
	Deadline                                   time.Time
}

type DecisionPermit struct {
	pairing *Pairing
	subject EffectSubject
}

func (b *Pairing) Bind(who Principal, s EffectSubject) (*DecisionPermit, error) {
	if b == nil || b.manager != who || !b.Live(s.Task, s.Workspace) {
		return nil, ErrForbidden
	}
	if r := b.review; r.ID != "" && (r.Run != s.Run || r.ID != s.ID || r.Sequence != s.Sequence || r.Digest != s.Digest) {
		return nil, ErrForbidden
	}
	return &DecisionPermit{b, s}, nil
}

func (d *DecisionPermit) Commit(ctx context.Context, s EffectSubject, write func() error) error {
	if d == nil || d.subject != s {
		return ErrForbidden
	}
	b := d.pairing
	b.task.store.mu.Lock()
	defer b.task.store.mu.Unlock()
	if ctx.Err() != nil || !b.liveLocked(s.Task, s.Workspace) || validWorkspace(s.Workspace, true) != nil {
		return ErrForbidden
	}
	return write()
}

func (b *Pairing) TaskCommit(ctx context.Context, task, workspace string, write func() error) error {
	if b == nil {
		return ErrForbidden
	}
	b.task.store.mu.Lock()
	defer b.task.store.mu.Unlock()
	if ctx.Err() != nil || b.review.ID != "" || !b.liveLocked(task, workspace) {
		return ErrForbidden
	}
	return write()
}

func (d *DecisionPermit) EraseChunk(ctx context.Context, subject EffectSubject, fn func(context.Context) error) error {
	if d == nil || subject.ID != "memory-erase" || subject.Deadline.IsZero() {
		return ErrForbidden
	}
	b := d.pairing
	s := b.task.store
	s.effectFence.RLock()
	defer s.effectFence.RUnlock()
	if err := d.Commit(ctx, subject, func() error { return nil }); err != nil {
		return err
	}
	end := subject.Deadline
	if b.expires.Before(end) {
		end = b.expires
	}
	if !time.Now().Before(end) {
		return ErrExpired
	}
	ctx, cancel := context.WithDeadline(ctx, end)
	defer cancel()
	stopTask := context.AfterFunc(b.taskLife, cancel)
	defer stopTask()
	stopManager := context.AfterFunc(b.managerLife, cancel)
	defer stopManager()
	return fn(ctx)
}
