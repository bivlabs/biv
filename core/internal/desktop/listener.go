package desktop

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/protocol"
)

const callLimit = 30 * time.Second

type Listener struct {
	socket net.Listener
	status net.Listener
	dir    string
	token  string
	wg     sync.WaitGroup

	mu             sync.Mutex
	closed         bool
	conn           net.Conn
	client         *Client
	control        *Controller
	changed        chan struct{}
	gen, refusedAt uint64
	refusal        Refusal
	waits          int
	taken          bool
}

func (l *Listener) BindController(control *Controller) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.control = control
	l.reportLocked()
}

func (l *Listener) reportLocked() *Permissions {
	client := l.client
	if client != nil {
		select {
		case <-client.done:
			client = nil
		default:
		}
	}
	var p Permissions
	if client != nil {
		p = client.Permissions()
	}
	if l.control != nil {
		l.control.helper(client, p)
	}
	if client == nil {
		return nil
	}
	return &p
}

func Listen(dir string) (*Listener, error) {
	if err := PrivateDir(dir); err != nil {
		return nil, err
	}
	if err := PrivateDir(filepath.Join(dir, "shots")); err != nil {
		return nil, err
	}
	socket, err := bindSocket(filepath.Join(dir, "helper.sock"))
	if err != nil {
		return nil, err
	}
	token, err := publishToken(dir)
	if err != nil {
		return nil, errors.Join(err, socket.Close())
	}
	l := &Listener{socket: socket, dir: dir, token: token, changed: make(chan struct{})}
	l.wg.Go(l.accept)
	return l, nil
}

func (l *Listener) accept() {
	for {
		conn, err := l.socket.Accept()
		if err != nil {
			return
		}
		l.mu.Lock()
		if l.client != nil {
			select {
			case <-l.client.done:
				l.conn, l.client = nil, nil
				l.reportLocked()
			default:
			}
		}
		if l.closed || l.conn != nil {
			l.mu.Unlock()
			conn.Close()
			continue
		}
		l.conn = conn
		l.mu.Unlock()
		l.wg.Go(func() { l.serve(conn) })
	}
}

func (l *Listener) serve(conn net.Conn) {
	defer func() {
		l.mu.Lock()
		if l.conn == conn {
			l.conn, l.client = nil, nil
			l.reportLocked()
		}
		conn.Close()
		l.mu.Unlock()
	}()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return
	}
	r := bufio.NewReaderSize(conn, protocol.MaxMessageBytes)
	m, err := readMessage(r)
	if err != nil || m.Kind() != protocol.KindRequest || m.Method != HelloMethod {
		return
	}
	var hello Hello
	if json.Unmarshal(m.Params, &hello) != nil || hello.Version != Version || !authentic(l.token, hello.Token) {
		return
	}
	ack, err := json.Marshal(HelloResult{Version: Version})
	if err != nil {
		return
	}
	line, err := protocol.Encode(protocol.Message{ID: m.ID, Result: ack})
	if err != nil {
		return
	}
	if _, err := conn.Write(line); err != nil || conn.SetDeadline(time.Time{}) != nil {
		return
	}
	if hello.Refused != "" {
		l.mu.Lock()
		if !l.closed {
			l.gen++
			l.refusedAt, l.refusal = l.gen, Refusal{Reason: hello.Refused}
			close(l.changed)
			l.changed = make(chan struct{})
		}
		l.mu.Unlock()
		return
	}
	c := newClient(conn, hello.Permissions, l.dir)
	c.hosts = hello.Hosts
	c.permissionsChanged = func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.client == c {
			l.reportLocked()
		}
	}
	l.mu.Lock()
	if l.closed || l.waits == 0 {
		l.mu.Unlock()
		c.Close()
		return
	}
	l.client, l.taken = c, false
	l.reportLocked()
	l.gen++
	close(l.changed)
	l.changed = make(chan struct{})
	l.mu.Unlock()
	c.readLoop(r)
}

func readMessage(r *bufio.Reader) (protocol.Message, error) {
	line, err := r.ReadSlice('\n')
	if err != nil {
		return protocol.Message{}, err
	}
	msg, fault := protocol.Decode(line)
	if fault != nil {
		return protocol.Message{}, fault
	}
	return msg, nil
}

func (l *Listener) Current() *Client {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.client == nil {
		return nil
	}
	select {
	case <-l.client.done:
		return nil
	default:
		return l.client
	}
}

func (l *Listener) Client(ctx context.Context) (*Client, error) {
	wait, _ := l.Await()
	return wait(ctx)
}

func (l *Listener) Await() (wait func(context.Context) (*Client, error), stop func()) {
	l.mu.Lock()
	since := l.gen
	l.waits++
	l.mu.Unlock()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.waits--
			if l.waits == 0 && l.client != nil && !l.taken {
				l.client.Close()
			}
		})
	}
	wait = func(ctx context.Context) (*Client, error) {
		defer stop()
		ctx, cancel := context.WithTimeout(ctx, callLimit)
		defer cancel()
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			l.mu.Lock()
			if l.closed {
				l.mu.Unlock()
				return nil, net.ErrClosed
			}
			c, changed, refused, r := l.client, l.changed, l.refusedAt > since, l.refusal
			if c != nil {
				select {
				case <-c.done:
				default:
					l.taken = true
					l.mu.Unlock()
					return c, nil
				}
			}
			l.mu.Unlock()
			if refused {
				return nil, r
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-changed:
			}
		}
	}
	return wait, stop
}

func (l *Listener) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		l.wg.Wait()
		return nil
	}
	l.closed = true
	close(l.changed)
	if l.conn != nil {
		l.conn.Close()
	}
	err := errors.Join(os.Remove(filepath.Join(l.dir, "token")), l.socket.Close())
	if l.status != nil {
		err = errors.Join(err, l.status.Close())
	}
	l.mu.Unlock()
	l.wg.Wait()
	return err
}
