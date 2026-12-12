package desktop

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bivlabs/biv/core/internal/desktop/screen"
)

var errStopped = errors.New("You stopped Biv. It will continue after your next message.")

type Controller struct {
	mu       sync.Mutex
	owner    *Turn
	latchErr error
	live     liveState
}

type Turn struct {
	Notice        screen.Sink
	stopNoticeErr error
	ctl           *Controller
	helper        Helper
	dir, thread   string
	grantWait     time.Duration
	mu            sync.Mutex
	client        *Client
	ended, asked  bool
	begun         bool
	repairErr     error
	changed       chan struct{}
	rearm         atomic.Bool
}

func (c *Controller) Turn(helper Helper, dataDir, thread string) *Turn {
	return &Turn{ctl: c, helper: helper, dir: filepath.Join(dataDir, "helper"), thread: thread, grantWait: 2 * time.Minute, changed: make(chan struct{}, 1)}
}

func latch(dir string) string { return filepath.Join(dir, "stopped") }

func Resume(helperDir string) error {
	err := os.Remove(latch(helperDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (c *Controller) UserMessage(dataDir, thread string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	dir := filepath.Join(dataDir, "helper")
	b, err := os.ReadFile(latch(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || (string(b) != idleStop && string(b) != thread) {
		return err
	}
	if err := Resume(dir); err != nil {
		return err
	}
	return c.publishLocked()
}

func (t *Turn) event(ev Event) {
	switch ev.Method {
	case Stopped, Intervened:
		t.ctl.mu.Lock()
		defer t.ctl.mu.Unlock()
		t.stopNoticeErr = errors.Join(t.stopNoticeErr, t.ctl.stopLocked(t.dir, t))
	case PermissionsChanged:
		select {
		case t.changed <- struct{}{}:
		default:
		}
	}
}

func (t *Turn) CheckAct() error {
	t.ctl.mu.Lock()
	defer t.ctl.mu.Unlock()
	if t.ctl.latchErr != nil {
		return errors.Join(errStopped, t.ctl.latchErr)
	}
	_, err := os.Lstat(latch(t.dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errStopped
}

func (t *Turn) Client(ctx context.Context, act bool) (*Client, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ended {
		return nil, errors.New("computer task ended")
	}
	if t.helper == nil {
		return nil, errors.New("Biv can't use this Mac here.")
	}
	t.ctl.mu.Lock()
	if t.ctl.owner != nil && t.ctl.owner != t {
		t.ctl.mu.Unlock()
		return nil, errors.Join(errors.New("the computer is busy with another task"), t.Notice.Emit("busy", "", ""))
	}
	t.ctl.owner = t
	t.ctl.mu.Unlock()
	if act {
		if err := t.CheckAct(); err != nil {
			return nil, err
		}
	}
	if t.repairErr != nil {
		return nil, t.repairErr
	}
	if t.client != nil {
		select {
		case <-t.client.Done():
			t.detach()
		default:
		}
	}
	if t.client == nil {
		c, err := t.ensure(ctx)
		if err != nil {
			return nil, err
		}
		t.attach(c)
	}
	p := t.client.Permissions()
	if !p.Accessibility || !p.ScreenRecording {
		if err := t.repair(ctx, p); err != nil {
			t.repairErr = err
			return nil, err
		}
	}
	if !t.begun {
		if err := t.client.call(ctx, TaskBeginMethod, struct{}{}, &struct{}{}); err != nil {
			t.client.Close()
			t.detach()
			return nil, err
		}
		t.begun = true
		if err := t.using(); err != nil {
			return nil, err
		}
	}
	if act && t.rearm.Swap(false) {
		if err := t.CheckAct(); err != nil {
			t.rearm.Store(true)
			return nil, err
		}
		if err := t.client.call(ctx, TaskBeginMethod, struct{}{}, &struct{}{}); err != nil {
			t.rearm.Store(true)
			return nil, err
		}
		if err := t.using(); err != nil {
			return nil, err
		}
	}
	if act {
		if err := t.CheckAct(); err != nil {
			return nil, err
		}
	}
	return t.client, nil
}

func (t *Turn) ensure(ctx context.Context) (*Client, error) {
	client, err := t.helper.Ensure(context.WithValue(ctx, wantKey{}, t))
	if err == nil || ctx.Err() != nil {
		return client, err
	}
	var refusal Refusal
	if errors.As(err, &refusal) {
		t.repairErr = errors.Join(err, t.Notice.Emit("computer_refused", refusal.Reason, ""))
	} else {
		t.repairErr = errors.Join(err, t.Notice.Emit("computer_unavailable", "", ""))
	}
	return nil, t.repairErr
}

type wantKey struct{}

func Want(ctx context.Context) (release func() error, err error) {
	t, _ := ctx.Value(wantKey{}).(*Turn)
	if t == nil {
		return func() error { return nil }, nil
	}
	c := t.ctl
	c.mu.Lock()
	c.live.wanted = t.thread
	err = c.publishLocked()
	c.mu.Unlock()
	return func() error {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.live.wanted != t.thread {
			return nil
		}
		c.live.wanted = ""
		return c.publishLocked()
	}, errors.Join(err, t.Notice.Emit("computer_waiting", "", ""))
}

func (t *Turn) using() error {
	t.ctl.mu.Lock()
	defer t.ctl.mu.Unlock()
	if t.rearm.Load() {
		return nil
	}
	t.ctl.live.control = t.client
	return errors.Join(t.ctl.publishLocked(), t.Notice.Emit("using", "", ""))
}

func (t *Turn) attach(c *Client) {
	c.mu.Lock()
	c.notify = t.event
	c.mu.Unlock()
	t.client = c
}

func (t *Turn) detach() {
	t.client.mu.Lock()
	t.client.notify = nil
	t.client.mu.Unlock()
	t.ctl.mu.Lock()
	if t.ctl.live.control == t.client {
		t.ctl.live.control = nil
		t.stopNoticeErr = errors.Join(t.stopNoticeErr, t.ctl.publishLocked())
	}
	t.ctl.mu.Unlock()
	t.client = nil
	t.begun = false
}

func (t *Turn) repair(ctx context.Context, p Permissions) error {
	if t.asked {
		return t.requireGrants()
	}
	t.asked = true
	terminal := terminalName(t.client)
	wait, cancel := context.WithTimeout(ctx, t.grantWait)
	defer cancel()
	for _, pane := range []Pane{Accessibility, ScreenRecording} {
		granted := func() bool {
			v := t.client.Permissions()
			if pane == Accessibility {
				return v.Accessibility
			}
			return v.ScreenRecording
		}
		if granted() {
			continue
		}
		if err := t.client.OpenPermission(ctx, pane); err != nil {
			if pane == ScreenRecording && errors.Is(err, net.ErrClosed) {
				return t.restartTerminal(ctx)
			}
			return err
		}
		if err := t.Notice.Emit(string(pane)+"_opened", terminal, ""); err != nil {
			return err
		}
		if !granted() {
			if err := t.Notice.Emit("permission_waiting", string(pane), ""); err != nil {
				return err
			}
		}
		for !granted() {
			select {
			case <-t.changed:
			case <-t.client.Done():
				if pane != ScreenRecording {
					return net.ErrClosed
				}
				return t.restartTerminal(ctx)
			case <-wait.Done():
				err := errors.New("timed out waiting for computer permissions")
				if ctx.Err() != nil {
					return err
				}
				return errors.Join(err, t.Notice.Emit("permission_timed_out", terminal, ""))
			}
		}
		if err := t.Notice.Emit("permission_granted", string(pane), ""); err != nil {
			return err
		}
	}
	if !p.ScreenRecording {
		return t.restartTerminal(ctx)
	}
	return t.requireGrants()
}

func (t *Turn) restartTerminal(ctx context.Context) error {
	c := t.client
	var err error
	if t.begun {
		if err = t.endFrame(ctx); errors.Is(err, net.ErrClosed) {
			err = nil
		}
	} else {
		t.detach()
	}
	terminal, named := terminalName(c), "your terminal app"
	if terminal != "" {
		named = terminal
	}
	restart := fmt.Errorf("Quit and reopen %s so Screen Recording takes effect, then continue with /resume.", named)
	return errors.Join(restart, err, c.Close(), t.ctl.closed(c), t.Notice.Emit("terminal_restart", terminal, ""))
}

func terminalName(c *Client) string {
	if hosts := c.Hosts(); len(hosts) > 0 {
		return hosts[len(hosts)-1].Name
	}
	return ""
}

func (t *Turn) requireGrants() error {
	v := t.client.Permissions()
	if !v.Accessibility {
		return errors.New("Allow Accessibility access so Biv can use this Mac.")
	}
	if !v.ScreenRecording {
		return errors.New("Allow Screen Recording so Biv can see the window.")
	}
	return nil
}

func (t *Turn) endFrame(ctx context.Context) error {
	c := t.client
	err := c.call(ctx, TaskEndMethod, struct{}{}, &struct{}{})
	if err != nil {
		c.Close()
	}
	t.detach()
	return err
}

func (t *Turn) End(ctx context.Context) error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ended = true
	var err error
	if c := t.client; c != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if t.begun {
			err = t.endFrame(ctx)
		} else {
			t.detach()
		}
		err = errors.Join(err, c.Close(), t.ctl.closed(c))
	}
	t.ctl.mu.Lock()
	defer t.ctl.mu.Unlock()
	if t.ctl.owner == t {
		t.ctl.owner = nil
	}
	return errors.Join(err, t.stopNoticeErr)
}
