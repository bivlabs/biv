package conn

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"sync"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/activation"
)

type Config struct {
	NoReconnect             bool
	Pairing                 bool
	Workspace, DecisionFile string
	Socket                  string
	Client                  p.ClientInfo
	Dial                    func(context.Context, string, string) (net.Conn, error)
	Wait                    func(context.Context, time.Duration) error
}

type Event struct {
	Attach       *p.AttachResult
	Notification *p.Message
	Disconnected error
	Reconnecting bool
}

type Client struct {
	decision     *wire
	decisionTask *wire
	eraseTask    *wire
	cfg          Config
	capability   string
	management   bool
	cancel       context.CancelFunc
	done         chan struct{}
	events       chan Event
	mu           sync.RWMutex
	current      *wire
	hello        p.InitializeResult
}

func Open(ctx context.Context, cfg Config, taskCapability string, saved p.AttachParams) (*Client, error) {
	return open(ctx, cfg, taskCapability, saved, false)
}

func open(parent context.Context, cfg Config, path string, saved p.AttachParams, management bool) (*Client, error) {
	if saved.After != nil {
		saved.After = new(*saved.After)
	}
	if cfg.Dial == nil {
		cfg.Dial = (&net.Dialer{}).DialContext
	}
	if cfg.Wait == nil {
		cfg.Wait = wait
	}
	ctx, cancel := context.WithCancel(parent)
	c := &Client{cfg: cfg, capability: path, management: management, cancel: cancel, done: make(chan struct{}), events: make(chan Event, 64)}
	w, attach, err := c.connect(ctx, saved)
	if err != nil {
		cancel()
		return nil, err
	}
	go c.run(ctx, w, attach, saved)
	return c, nil
}

func wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Client) connect(ctx context.Context, cursor p.AttachParams) (*wire, *p.AttachResult, error) {
	token, err := activation.ReadCapability(c.capability, c.cfg.Socket)
	if err != nil {
		return nil, nil, err
	}
	socket, err := c.cfg.Dial(ctx, "unix", c.cfg.Socket)
	if err != nil {
		return nil, nil, err
	}
	w := newWire(ctx, socket)
	var hello p.InitializeResult
	err = w.handshake("session/initialize", p.InitializeParams{Client: c.cfg.Client, Protocol: Version, Features: p.Features, Credential: token}, &hello)
	if err == nil && (hello.Protocol != Version || hello.Incarnation == "") {
		err = errors.New("incompatible engine initialization")
	}
	var cut *p.AttachResult
	if err == nil && !c.management {
		if c.cfg.Pairing && c.cfg.DecisionFile != "" {
			var q p.ApprovalPairResult
			err = w.handshake("approval/pair", p.ApprovalPairParams{Workspace: c.cfg.Workspace}, &q)
			if err == nil {
				err = c.openDecision(ctx, w, q, c.cfg.DecisionFile, hello)
			}
		}
	}
	if err == nil && !c.management {
		cut = new(p.AttachResult)
		err = w.handshake("session/attach", cursor, cut)
		if err == nil && !validCut(*cut, hello.Incarnation, cursor) {
			err = errors.New("invalid attach cursor or snapshot")
		}
	}
	if err != nil {
		c.dropDecision(w)
		w.close()
		return nil, nil, err
	}
	c.mu.Lock()
	c.current, c.hello = w, hello
	c.mu.Unlock()
	return w, cut, nil
}

func validCut(a p.AttachResult, incarnation string, cursor p.AttachParams) bool {
	if a.Incarnation != incarnation {
		return false
	}
	switch a.Mode {
	case p.AttachSnapshot:
		return a.Snapshot != nil
	case p.AttachReplay:
		return a.Snapshot == nil && cursor.After != nil && cursor.Incarnation == incarnation && a.From == *cursor.After && a.Seq >= a.From
	default:
		return false
	}
}

func (c *Client) Initialized() p.InitializeResult {
	c.mu.RLock()
	defer c.mu.RUnlock()
	r := c.hello
	r.Features = slices.Clone(r.Features)
	return r
}

func (c *Client) Events() <-chan Event { return c.events }
func (c *Client) Close()               { c.cancel(); <-c.done }

func (c *Client) run(ctx context.Context, w *wire, a *p.AttachResult, cursor p.AttachParams) {
	defer close(c.done)
	defer close(c.events)
	for {
		if a != nil {
			if a.Mode == p.AttachSnapshot {
				cursor = p.AttachParams{Incarnation: a.Incarnation, After: new(a.Seq)}
			}
			select {
			case c.events <- Event{Attach: a}:
			case <-ctx.Done():
			}
		}
		err := c.receive(w, &cursor)
		c.dropDecision(w)
		c.mu.Lock()
		c.current = nil
		c.mu.Unlock()
		if ctx.Err() != nil || c.management || c.cfg.NoReconnect {
			return
		}
		select {
		case c.events <- Event{Disconnected: err}:
		case <-ctx.Done():
			return
		}
		for delay := 100 * time.Millisecond; ; delay = min(2*delay, 3*time.Second) {
			if c.cfg.Wait(ctx, delay) != nil {
				return
			}
			if delay == 100*time.Millisecond {
				select {
				case c.events <- Event{Reconnecting: true}:
				case <-ctx.Done():
					return
				}
			}
			w, a, err = c.connect(ctx, cursor)
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				return
			}
		}
	}
}

func (c *Client) receive(w *wire, cursor *p.AttachParams) error {
	var writer sync.WaitGroup
	writer.Go(w.writer)
	defer func() { close(w.done); w.close(); writer.Wait() }()
	for {
		m, err := w.read()
		if err != nil {
			return err
		}
		switch m.Kind() {
		case p.KindResponse:
			if err = w.respond(m); err != nil {
				return err
			}
		case p.KindNotification:
			var change p.Change
			if err = json.Unmarshal(m.Params, &change); err != nil || change.Seq == 0 {
				return errors.New("notification without sequence")
			}
			select {
			case c.events <- Event{Notification: &m}:
				if cursor.After == nil || change.Seq > *cursor.After {
					cursor.After = new(change.Seq)
				}
			default:
				return errors.New("screen notification queue full")
			}
		default:
			return errors.New("unexpected engine request")
		}
	}
}

func (c *Client) socket() (*wire, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.current == nil {
		return nil, ErrDisconnected
	}
	return c.current, nil
}
