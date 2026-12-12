package supervise

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/bivlabs/biv/core/internal/desktop"
)

const connectWait = 30 * time.Second

type Supervisor struct {
	listener *desktop.Listener
	wait     time.Duration
	waiting  func()
}

func Listen(dir string) (*Supervisor, error) {
	l, err := desktop.Listen(filepath.Join(dir, "helper"))
	if err != nil {
		return nil, err
	}
	if err := l.ListenStatus(); err != nil {
		return nil, errors.Join(err, l.Close())
	}
	return &Supervisor{listener: l, wait: connectWait}, nil
}

func (s *Supervisor) BindController(control *desktop.Controller) {
	s.listener.BindController(control)
}

func (s *Supervisor) Ensure(ctx context.Context) (*desktop.Client, error) {
	await, stop := s.listener.Await()
	defer stop()
	if c := s.listener.Current(); c != nil {
		if err := c.Close(); err != nil {
			return nil, err
		}
	}
	if s.waiting != nil {
		s.waiting()
	}
	release, err := desktop.Want(ctx)
	if err != nil {
		return nil, errors.Join(err, release())
	}
	wait, cancel := context.WithTimeout(ctx, s.wait)
	defer cancel()
	c, err := await(wait)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		err = desktop.ErrUnavailable
	}
	return c, errors.Join(err, release())
}

func (s *Supervisor) Close() error {
	return s.listener.Close()
}
