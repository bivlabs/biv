package service

import (
	"context"
	"sync"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/desktop"
	p "github.com/bivlabs/biv/core/protocol"
)

type Computer struct {
	Controller *desktop.Controller
	mu         sync.Mutex
	receipts   map[[2]string]p.ComputerResult
}

func ComputerReading(s desktop.State) p.Computer {
	out := p.Computer{Available: s.Available, Active: s.Active, Paused: s.Paused, Wanted: p.ThreadID(s.Wanted), Display: p.Display{Title: "Biv"}}
	if s.Active && s.App.BundleID != "" {
		out.App = &p.ComputerApp{Name: s.App.Name, BundleID: s.App.BundleID}
	}
	return out
}

func (c *Computer) Status(_ context.Context, who control.Principal, _ p.Empty) (p.ComputerResult, error) {
	if err := require(who, "read"); err != nil {
		return p.ComputerResult{}, err
	}
	s, err := c.Controller.Status()
	return p.ComputerResult{Computer: ComputerReading(s)}, err
}

func (c *Computer) Pause(_ context.Context, who control.Principal, q p.ComputerPauseParams) (p.ComputerResult, error) {
	if err := require(who, "control"); err != nil {
		return p.ComputerResult{}, err
	}
	if !q.Paused || q.RequestKey == "" || len(q.RequestKey) > 128 {
		return p.ComputerResult{}, core.ErrInvalid
	}
	key := [2]string{who.Descriptor().ID, q.RequestKey}
	c.mu.Lock()
	defer c.mu.Unlock()
	if out, ok := c.receipts[key]; ok {
		return out, nil
	}
	s, err := c.Controller.Pause()
	if err != nil {
		return p.ComputerResult{}, err
	}
	out := p.ComputerResult{Computer: ComputerReading(s)}
	if c.receipts == nil {
		c.receipts = make(map[[2]string]p.ComputerResult)
	}
	c.receipts[key] = out
	return out, nil
}
