package desktop

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/protocol"
)

type Client struct {
	conn        net.Conn
	dir         string
	permissions Permissions
	hosts       []App
	writer      chan struct{}
	events      chan Event
	done        chan struct{}
	closeOnce   sync.Once

	permissionsChanged func()

	mu      sync.Mutex
	notify  func(Event)
	stopped bool
	changes chan struct{}
	latest  Permissions
	nextID  uint64
	pending map[string]chan protocol.Message
}

func newClient(conn net.Conn, permissions Permissions, dir string) *Client {
	return &Client{conn: conn, dir: dir, permissions: permissions, latest: permissions, changes: make(chan struct{}), writer: make(chan struct{}, 1),
		events: make(chan Event, 16), done: make(chan struct{}), pending: make(map[string]chan protocol.Message)}
}

func (c *Client) InitialPermissions() Permissions { return c.permissions }
func (c *Client) Hosts() []App                    { return c.hosts }
func (c *Client) Events() <-chan Event            { return c.events }
func (c *Client) Done() <-chan struct{}           { return c.done }

func (c *Client) Changes() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.changes
}

func (c *Client) Stopped() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stopped
}

func (c *Client) Permissions() Permissions {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.latest
}

func (c *Client) Close() (err error) {
	c.closeOnce.Do(func() {
		close(c.done)
		err = c.conn.Close()
	})
	return err
}

func (c *Client) readLoop(r *bufio.Reader) {
	defer close(c.events)
	defer c.Close()
	for {
		m, err := readMessage(r)
		if err != nil {
			return
		}
		switch m.Kind() {
		case protocol.KindResponse:
			c.mu.Lock()
			ch := c.pending[m.ID]
			delete(c.pending, m.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		case protocol.KindNotification:
			event := Event{Method: m.Method}
			switch m.Method {
			case PermissionsChanged:
				if json.Unmarshal(m.Params, &event.Permissions) != nil {
					return
				}
				c.mu.Lock()
				c.latest = event.Permissions
				c.mu.Unlock()
				if c.permissionsChanged != nil {
					c.permissionsChanged()
				}
			case AppLaunched, FocusedWindowChanged:
				c.mu.Lock()
				close(c.changes)
				c.changes = make(chan struct{})
				c.mu.Unlock()
				continue
			case Stopped, Intervened:
			default:
				return
			}
			c.mu.Lock()
			if m.Method != PermissionsChanged {
				c.stopped = true
			}
			if c.notify != nil {
				c.notify(event)
				c.mu.Unlock()
				continue
			}
			c.mu.Unlock()
			select {
			case c.events <- event:
			default:
				return
			}
		default:
			return
		}
	}
}

func (c *Client) call(ctx context.Context, method string, params, out any) error {
	ctx, cancel := context.WithTimeout(ctx, callLimit)
	defer cancel()
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	ch := make(chan protocol.Message, 1)
	c.mu.Lock()
	c.nextID++
	id := strconv.FormatUint(c.nextID, 10)
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()
	line, err := protocol.Encode(protocol.Message{ID: id, Method: method, Params: raw})
	if err != nil {
		return err
	}
	if err := c.write(ctx, line); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		select {
		case m := <-ch:
			return decodeResult(m, out)
		default:
			return net.ErrClosed
		}
	case m := <-ch:
		return decodeResult(m, out)
	}
}

func decodeResult(m protocol.Message, out any) error {
	if m.Error != nil {
		return m.Error
	}
	if len(m.Result) == 0 || m.Result[0] != '{' {
		return errors.New("expected helper result object")
	}
	return json.Unmarshal(m.Result, out)
}

func (c *Client) write(ctx context.Context, line []byte) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return net.ErrClosed
	case c.writer <- struct{}{}:
	}
	defer func() { <-c.writer }()
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	if err := c.conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		c.conn.SetWriteDeadline(time.Now())
		close(interrupted)
	})
	_, err := c.conn.Write(line)
	if !stop() {
		<-interrupted
	}
	if err != nil {
		c.Close()
		return errors.Join(ctx.Err(), err)
	}
	return nil
}
