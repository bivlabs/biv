package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

type attendanceKey struct{}

type attendanceConnection struct {
	life    context.Context
	pairing *control.Pairing
	canPair bool
	client  string
	mu      sync.RWMutex
	threads map[p.ThreadID]bool
}

func WithAttendanceConnection(ctx context.Context, who control.Principal) context.Context {
	return context.WithValue(ctx, attendanceKey{}, &attendanceConnection{client: access.Caller(who), life: ctx})
}

func ForgetAttendanceBindings(ctx context.Context) {
	if c, _ := ctx.Value(attendanceKey{}).(*attendanceConnection); c != nil {
		c.mu.Lock()
		c.threads = nil
		c.mu.Unlock()
	}
}

func (c *attendanceConnection) bind(thread p.ThreadID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.threads == nil {
		c.threads = make(map[p.ThreadID]bool)
	}
	c.threads[thread] = true
}

var ErrAttendanceUnavailable = errors.New("unattended starts are not available on this connection")

func reservationWorkspace(who control.Principal, workspace string) error {
	if !filepath.IsAbs(workspace) || workspace != filepath.Clean(workspace) {
		return core.ErrInvalid
	}
	if !access.Workspace(who, workspace) {
		return control.ErrForbidden
	}
	info, err := os.Stat(workspace)
	if err != nil || !info.IsDir() {
		return core.ErrInvalid
	}
	return nil
}

const maxForkLinks = 16

func forkSource(ctx context.Context, e *core.Engine, who control.Principal, source core.Run, history []core.Run, declaration p.Attendance, workspace string) error {
	if source.State == core.Running {
		return core.ErrConflict
	}
	if declaration == "" {
		return nil
	}
	if source.ID != history[len(history)-1].ID {
		return core.ErrConflict
	}
	tree, err := FinalReceipt(ctx, e, source.ID)
	if err != nil {
		return err
	}
	if tree == nil {
		return core.ErrConflict
	}
	links := 0
	for _, r := range history {
		if r.Request.Fork != nil {
			links++
		}
	}
	if links >= maxForkLinks {
		return fmt.Errorf("%w: conversation history is too deep to fork; start a new conversation", core.ErrInvalid)
	}
	return reservationWorkspace(who, workspace)
}

func resumable(visible bool, run core.Run, mode p.ResumeMode) error {
	if !visible {
		return control.ErrForbidden
	}
	if run.ParentRunID == "" && run.Request.Loop.Version == 1 && run.Attendance == p.Unattended {
		return nil
	}
	if mode == p.ResumeObserve {
		return core.ErrNotFound
	}
	return control.ErrForbidden
}

func connectionFor(ctx context.Context, who control.Principal) *attendanceConnection {
	c, _ := ctx.Value(attendanceKey{}).(*attendanceConnection)
	if c == nil || c.client == "" || c.client != access.Caller(who) || ctx.Err() != nil {
		return nil
	}
	return c
}

func checkAttendance(ctx context.Context, who control.Principal, declaration p.Attendance) error {
	c := connectionFor(ctx, who)
	switch declaration {
	case "":
		return nil
	case p.Attended, p.Unattended:
		if c == nil {
			return ErrAttendanceUnavailable
		}
	default:
		return core.ErrInvalid
	}
	return nil
}

func checkThreadBinding(ctx context.Context, who control.Principal, thread p.ThreadID, declaration p.Attendance) error {
	kind := core.ThreadAttendance(core.SessionID(thread))
	c := connectionFor(ctx, who)
	if kind == "" {
		if declaration == "" {
			return nil
		}
		return ErrAttendanceUnavailable
	}
	if c == nil || declaration != "" && declaration != kind {
		return ErrAttendanceUnavailable
	}
	return c.whileBound(thread, func() error { return nil })
}

func adoptAttended(ctx context.Context, s *Threads, who control.Principal, thread p.ThreadID, declaration p.Attendance) {
	if core.ThreadAttendance(core.SessionID(thread)) != p.Attended || declaration != "" && declaration != p.Attended {
		return
	}
	c := connectionFor(ctx, who)
	if c == nil {
		return
	}
	c.mu.RLock()
	pairing, bound := c.pairing, c.threads[thread]
	c.mu.RUnlock()
	if bound || pairing == nil {
		return
	}
	workspace, ok := adoptableWorkspace(ctx, s, who, thread)
	if !ok || !pairing.Live(c.client, workspace) {
		return
	}
	s.mu.Lock()
	c.bind(thread)
	s.holdBoundLocked(c, thread)
	s.mu.Unlock()
}

func adoptableWorkspace(ctx context.Context, s *Threads, who control.Principal, thread p.ThreadID) (string, bool) {
	runs, err := s.history(ctx, who, thread)
	if err != nil {
		return "", false
	}
	workspace := ""
	for _, r := range runs {
		if p.ThreadID(r.SessionID) != thread {
			continue
		}
		if !access.OwnsTask(who, r.Request.ClientID) {
			return "", false
		}
		workspace = r.Request.Workspace
	}
	if workspace != "" {
		return workspace, true
	}
	r, ok := s.reserved(thread)
	return r.workspace, ok && r.client != "" && access.OwnsTask(who, r.client)
}

func (c *attendanceConnection) whileBound(thread p.ThreadID, write func() error) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.threads[thread] {
		return ErrAttendanceUnavailable
	}
	return write()
}
