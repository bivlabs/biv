package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/reminders"
	"github.com/bivlabs/biv/core/internal/service/access"
	"github.com/bivlabs/biv/core/internal/store/reservations"
	store "github.com/bivlabs/biv/core/internal/store/threadindex"
	p "github.com/bivlabs/biv/core/protocol"
)

type Threads struct {
	access.Checks
	Lang             present.Lang
	Language         *Language
	Pictures         *PicturesLocal
	PreviewWindow    func(context.Context, string, string, browser.Preview) error
	PreviewResolver  PreviewResolver
	SubscriptionZone func() *time.Location
	Index            ThreadListIndex
	Recall           core.ConversationIndex
	Policy           func(turnpolicy.Grants, bool, int) turnpolicy.Options
	Availability     func(provider.Name, provider.AuthMode) string
	Reserve          func(p.Thread) error
	Durable          *reservations.Store
	Reminders        *reminders.Store
	Leaving          *ThreadRemoval
	ExportCheckpoint func(context.Context) error
	mu               sync.Mutex
	erases           map[*control.Pairing]*memoryErasePlan
	afterEraseChunk  func(int)
	empty            map[p.ThreadID]reservation
	bound            map[p.ThreadID]map[*attendanceConnection]int
	leaveReaders     map[p.ThreadID]map[*attendanceConnection]bool
	keys             map[string]p.ThreadID
	locks            [64]sync.Mutex
	salt             string
}

type ThreadListIndex interface {
	ListThreads(context.Context, []core.Run, string) ([]store.Thread, bool)
}

type HistoryIndex interface {
	ThreadListIndex
	Search(context.Context, string, int, time.Time, []core.Run, func(string, uint64) bool) (core.ConversationSearch, bool)
}

func NewHistoryReaders(e *core.Engine, lang present.Lang, index HistoryIndex) (*Threads, core.ConversationIndex) {
	s := NewThreads(e, lang)
	if index == nil {
		return s, nil
	}
	s.Index, s.Recall = index, index.Search
	return s, index.Search
}

type reservation struct {
	attendance    p.Attendance
	origin        core.ReservationOrigin
	workspace     string
	parent        p.ThreadID
	fork          *core.ForkReference
	removeOnLeave bool
	client        string
}

func (r reservation) thread() p.Thread {
	return p.Thread{ID: p.ThreadID(r.origin.Session), Workspace: r.workspace, CreatedAt: r.origin.CreatedAt, UpdatedAt: r.origin.CreatedAt,
		RemoveOnLeave: r.removeOnLeave}
}

func NewThreads(e *core.Engine, lang present.Lang) *Threads {
	return &Threads{Checks: access.Checks{Engine: e}, PreviewResolver: localPreviewResolver{e}, Lang: lang, Policy: turnpolicy.Interactive, empty: map[p.ThreadID]reservation{}, keys: map[string]p.ThreadID{}, salt: rand.Text()}
}

func require(p control.Principal, grant string) error {
	if !p.Valid() || !p.OwnerScope() || !access.Grant(p, grant) {
		return control.ErrForbidden
	}
	return nil
}

func hash(b []byte) string { v := sha256.Sum256(b); return hex.EncodeToString(v[:]) }
func (s *Threads) mutation(p control.Principal, method, key string, params any) (core.MutationRecord, func(), error) {
	if key == "" {
		return core.MutationRecord{}, nil, core.ErrInvalid
	}
	identity, _ := json.Marshal([3]string{access.Caller(p), method, key})
	data, err := json.Marshal(params)
	if err != nil {
		return core.MutationRecord{}, nil, err
	}
	sum := sha256.Sum256(identity)
	lock := &s.locks[int(sum[0])%len(s.locks)]
	lock.Lock()
	return core.MutationRecord{Key: hex.EncodeToString(sum[:]), Digest: hash(data)}, lock.Unlock, nil
}

func (s *Threads) receipt(m core.MutationRecord) (core.Event, bool, error) {
	e, ok, err := core.LookupMutation(s.Engine, m.Key)
	if !ok || err != nil {
		return e, ok, err
	}
	digest := e.Mutation.Digest
	if r := e.Mutation.Reservation; r != nil && r.Key == m.Key {
		digest = r.Digest
	}
	if digest != m.Digest {
		return core.Event{}, false, core.ErrConflict
	}
	return e, true, nil
}

func (s *Threads) Start(ctx context.Context, who control.Principal, q p.ThreadStartParams) (p.ThreadResult, error) {
	if err := checkAttendance(ctx, who, q.Attendance); err != nil {
		return p.ThreadResult{}, err
	}
	if err := require(who, "submit"); err != nil {
		return p.ThreadResult{}, err
	}
	if err := reservationWorkspace(who, q.Workspace); err != nil {
		return p.ThreadResult{}, err
	}
	m, release, err := s.mutation(who, "thread/start", q.RequestKey, q)
	if err != nil {
		return p.ThreadResult{}, err
	}
	defer release()
	return s.reserve(ctx, who, m, reservation{workspace: q.Workspace, attendance: q.Attendance, removeOnLeave: q.RemoveOnLeave})
}

func (s *Threads) Fork(ctx context.Context, who control.Principal, q p.ThreadForkParams) (p.ThreadResult, error) {
	if err := checkAttendance(ctx, who, q.Attendance); err != nil {
		return p.ThreadResult{}, err
	}
	if q.Attendance == "" && core.ThreadAttendance(core.SessionID(q.Thread)) != "" {
		return p.ThreadResult{}, ErrAttendanceUnavailable
	}
	if err := require(who, "submit"); err != nil {
		return p.ThreadResult{}, err
	}
	if err := require(who, "read"); err != nil {
		return p.ThreadResult{}, err
	}
	runs, err := s.history(ctx, who, q.Thread)
	if err != nil {
		return p.ThreadResult{}, err
	}
	for _, r := range runs {
		if p.TurnID(r.ID) == q.AfterTurn && p.ThreadID(r.SessionID) == q.Thread {
			workspace, from, err := movedFork(ctx, s.Engine, who, q.Workspace, r.Request.Workspace)
			if err != nil {
				return p.ThreadResult{}, err
			}
			if err := forkSource(ctx, s.Engine, who, r, runs, q.Attendance, workspace); err != nil {
				return p.ThreadResult{}, err
			}
			m, release, err := s.mutation(who, "thread/fork", q.RequestKey, q)
			if err != nil {
				return p.ThreadResult{}, err
			}
			defer release()
			return s.reserve(ctx, who, m, reservation{attendance: q.Attendance, workspace: workspace, parent: q.Thread, fork: &core.ForkReference{RunID: r.ID, Sequence: r.Sequence, From: from},
				removeOnLeave: q.RemoveOnLeave || leaveInherited(s, q.Thread)})
		}
	}
	return p.ThreadResult{}, core.ErrNotFound
}

func (s *Threads) reserve(ctx context.Context, who control.Principal, m core.MutationRecord, r reservation) (p.ThreadResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id, ok := s.keys[m.Key]; ok {
		existing := s.empty[id]
		if err := checkThreadBinding(ctx, who, id, r.attendance); err != nil {
			return p.ThreadResult{}, err
		}
		if existing.origin.Digest != m.Digest {
			return p.ThreadResult{}, core.ErrConflict
		}
		return p.ThreadResult{Thread: existing.thread()}, nil
	}
	if e, ok, err := s.receipt(m); err != nil {
		return p.ThreadResult{}, err
	} else if ok {
		if e.Run == nil || !s.Checks.Run(who, *e.Run) {
			return p.ThreadResult{}, control.ErrForbidden
		}
		r.origin = *e.Mutation.Reservation
		if err := checkThreadBinding(ctx, who, p.ThreadID(r.origin.Session), r.attendance); err != nil {
			return p.ThreadResult{}, err
		}
		return p.ThreadResult{Thread: r.thread()}, nil
	}
	r.origin, r.client = core.ReservationOrigin{Session: core.SessionID(rand.Text()), CreatedAt: time.Now().UTC(), Key: m.Key, Digest: m.Digest}, access.Caller(who)
	if r.attendance != "" {
		r.origin.Session = core.SessionID(string(r.attendance) + p.AttendanceSeparator + string(r.origin.Session))
	}
	t := r.thread()
	if err := who.Commit(ctx, func() error {
		if s.Durable != nil {
			record := reservations.Record{Thread: string(t.ID), Workspace: r.workspace, CreatedAt: r.origin.CreatedAt,
				Key: m.Key, Digest: m.Digest, Parent: string(r.parent), Client: r.client}
			if r.fork != nil {
				record.ForkRun, record.ForkSeq, record.ForkFrom = string(r.fork.RunID), r.fork.Sequence, r.fork.From
			}
			if err := s.Durable.Append(record); err != nil {
				return err
			}
		}
		if r.removeOnLeave {
			if err := leaveMarkReserved(s, t, r.attendance); err != nil {
				return err
			}
		}
		s.empty[t.ID], s.keys[m.Key] = r, t.ID
		if r.attendance != "" {
			c := ctx.Value(attendanceKey{}).(*attendanceConnection)
			c.bind(t.ID)
			s.holdBoundLocked(c, t.ID)
		}
		return nil
	}); err != nil {
		return p.ThreadResult{}, err
	}
	if s.Reserve != nil {
		if err := s.Reserve(t); err != nil {
			if s.Durable == nil {
				delete(s.empty, t.ID)
				delete(s.keys, m.Key)
			}
			return p.ThreadResult{}, err
		}
	}
	return p.ThreadResult{Thread: t}, nil
}

func (s *Threads) Recover(ctx context.Context, records []reservations.Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, record := range records {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, found, err := core.LookupMutation(s.Engine, record.Key); err != nil {
			return err
		} else if found {
			continue
		}
		id := p.ThreadID(record.Thread)
		r := reservation{workspace: record.Workspace, parent: p.ThreadID(record.Parent), client: record.Client,
			origin: core.ReservationOrigin{Session: core.SessionID(id), CreatedAt: record.CreatedAt, Key: record.Key, Digest: record.Digest}}
		if record.ForkRun != "" {
			r.fork = &core.ForkReference{RunID: core.RunID(record.ForkRun), Sequence: record.ForkSeq, From: record.ForkFrom}
		}
		s.empty[id], s.keys[record.Key] = r, id
	}
	return nil
}

func (s *Threads) ReservedThreads() []p.Thread {
	s.mu.Lock()
	defer s.mu.Unlock()
	threads := make([]p.Thread, 0, len(s.empty))
	for _, r := range s.empty {
		threads = append(threads, r.thread())
	}
	return threads
}

func (s *Threads) holdBoundLocked(c *attendanceConnection, thread p.ThreadID) {
	if s.bound == nil {
		s.bound = map[p.ThreadID]map[*attendanceConnection]int{}
	}
	if s.bound[thread] == nil {
		s.bound[thread] = map[*attendanceConnection]int{}
	}
	s.bound[thread][c]++
	context.AfterFunc(c.life, func() {
		s.mu.Lock()
		held := s.bound[thread]
		last := false
		if held != nil {
			if held[c]--; held[c] <= 0 {
				delete(held, c)
			}
			if last = len(held) == 0; last {
				delete(s.bound, thread)
			}
		}
		s.mu.Unlock()
		if last && s.Leaving != nil {
			s.Leaving.left(thread)
		}
	})
}

func (s *Threads) boundElsewhere(thread, asker p.ThreadID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.bound[thread] {
		if s.bound[asker][c] == 0 {
			return true
		}
	}
	return false
}

func (s *Threads) reserved(id p.ThreadID) (reservation, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.empty[id]
	return r, ok
}
