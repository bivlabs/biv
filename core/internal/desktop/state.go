package desktop

import (
	"errors"
	"os"
	"path/filepath"
)

type State struct {
	Available, Active, Paused bool
	App                       App
	Wanted                    string
}

const idleStop = "*"

type liveState struct {
	dir                string
	connected, control *Client
	permissions        Permissions
	app                App
	wanted             string
	publish            func(State) error
	last               *State
}

func (c *Controller) Observe(dataDir string, publish func(State) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.live.dir, c.live.publish, c.live.last = filepath.Join(dataDir, "helper"), publish, nil
	return c.publishLocked()
}

func (c *Controller) Status() (State, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readLocked()
}

func (c *Controller) readLocked() (State, error) {
	v := &c.live
	_, err := os.Lstat(latch(v.dir))
	paused := c.latchErr != nil || !errors.Is(err, os.ErrNotExist)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return State{}, err
	}
	available := v.connected != nil && v.permissions.Accessibility && v.permissions.ScreenRecording
	state := State{Available: available, Active: available && v.control == v.connected && !paused, Paused: paused, Wanted: v.wanted}
	if state.Active {
		state.App = v.app
	}
	if v.publish != nil && (v.last == nil || *v.last != state) {
		if err := v.publish(state); err != nil {
			return state, err
		}
		v.last = &state
	}
	return state, nil
}

func (c *Controller) publishLocked() error {
	if c.live.control == nil || c.live.control != c.live.connected || !c.live.permissions.Accessibility || !c.live.permissions.ScreenRecording {
		c.live.app = App{}
	}
	if c.live.publish == nil {
		return nil
	}
	_, err := c.readLocked()
	return err
}

func (t *Turn) SetApp(client *Client, app App) error {
	c := t.ctl
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.owner != t || c.live.control != client || c.live.connected != client {
		return nil
	}
	c.live.app = app
	return c.publishLocked()
}

func (c *Controller) helper(client *Client, p Permissions) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.live.connected, c.live.permissions = client, p
	_ = c.publishLocked()
}

func (c *Controller) closed(client *Client) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.live.connected != client {
		return nil
	}
	c.live.connected, c.live.permissions = nil, Permissions{}
	return c.publishLocked()
}

func (c *Controller) Pause() (State, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.stopLocked(c.live.dir, c.owner); err != nil {
		return State{}, err
	}
	return c.readLocked()
}

func (c *Controller) stopLocked(dir string, t *Turn) error {
	thread := idleStop
	if t != nil {
		t.rearm.Store(true)
		thread = t.thread
	}
	c.live.control = nil
	f, err := os.OpenFile(latch(dir), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return c.publishLocked()
	}
	if err == nil {
		_, err = f.WriteString(thread)
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		c.latchErr = err
	}
	err = errors.Join(err, c.publishLocked())
	if t != nil {
		err = errors.Join(err, t.Notice.Emit("stopped", "", ""))
	}
	return err
}
