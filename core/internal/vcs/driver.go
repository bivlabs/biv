package vcs

import (
	"context"
	"errors"
	"os/exec"
	"sync"
	"time"
)

type Driver interface {
	Detect(context.Context) error
	Start(context.Context, string, Turn) (Point, error)
	CommitTurn(context.Context, Point, string, Writes) (Change, error)
	Revert(context.Context, Change) (Undo, error)
}

type Turn struct {
	ID, ParentID string
}

type Point struct {
	Root, Branch, Head, TurnID, UserCommit, Keep string
	Created                                      bool
	LeftOut                                      []string
}

type Change struct {
	Point                       Point
	Start, End, Subject, Branch string
	Commits                     int
	Files, LeftOut              []string
	Notice                      string
	TrailerMatches              []string
	Attributed                  bool
	Reason                      Reason
}

type Undo struct {
	Commit, Notice            string
	Files, Conflicts, Choices []string
	Reason                    Reason
}

type Reason string

const (
	Uncertain Reason = "uncertain_attribution"
	Overlap   Reason = "target_overlap"
	Moved     Reason = "history_changed"
)

var ErrUnavailable = errors.New("Git is unavailable; file changes cannot be undone")

type systemGit struct {
	lookup   func(string) (string, error)
	timeout  time.Duration
	mu       sync.Mutex
	repos    map[string]*repoLock
	projects map[string]project
	copies   map[string]bool
	testEnv  []string
}

type repoLock struct {
	gate   chan struct{}
	active map[string]bool
	refs   int
}

func New() Driver {
	return &systemGit{lookup: exec.LookPath, timeout: 30 * time.Second, repos: make(map[string]*repoLock),
		projects: make(map[string]project), copies: make(map[string]bool)}
}

func (s *systemGit) lock(ctx context.Context, root string) (*repoLock, func(), error) {
	s.mu.Lock()
	r := s.repos[root]
	if r == nil {
		r = &repoLock{gate: make(chan struct{}, 1), active: make(map[string]bool)}
		s.repos[root] = r
	}
	r.refs++
	s.mu.Unlock()
	release := func(idle bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		r.refs--
		if r.refs == 0 && idle {
			delete(s.repos, root)
		}
	}
	select {
	case r.gate <- struct{}{}:
		return r, func() { idle := len(r.active) == 0; release(idle); <-r.gate }, nil
	case <-ctx.Done():
		release(false)
		return nil, nil, ctx.Err()
	}
}
