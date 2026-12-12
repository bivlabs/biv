package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	p "github.com/bivlabs/biv/core/protocol"
)

type delegatedLogins struct {
	mu      sync.Mutex
	current *delegatedAttempt
	changed chan struct{}
	wg      sync.WaitGroup
}

type delegatedAttempt struct {
	id, client, key string
	stop            context.CancelFunc
	ready, done     chan struct{}
	url             string
	err             error
}

func (d *delegatedLogins) signalLocked() {
	if d.changed != nil {
		close(d.changed)
		d.changed = nil
	}
}

func (d *delegatedLogins) pending() (bool, <-chan struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.changed == nil {
		d.changed = make(chan struct{})
	}
	if d.current != nil {
		select {
		case <-d.current.done:
		default:
			return true, d.changed
		}
	}
	return false, d.changed
}

func (d *delegatedLogins) admit(runtime context.Context, client, key string, status claudecode.Status) (*delegatedAttempt, error) {
	d.mu.Lock()
	t := d.current
	if t != nil && (t.client != client || t.key != key) {
		select {
		case <-t.done:
			t = nil
		default:
			d.mu.Unlock()
			return nil, core.ErrConflict
		}
	}
	if t == nil {
		task, stop := context.WithTimeout(runtime, 10*time.Minute)
		cmd, err := status.SignInProcess(task)
		if err != nil {
			d.mu.Unlock()
			stop()
			return nil, accountError(err)
		}
		t = &delegatedAttempt{id: "delegated_" + rand.Text(), client: client, key: key, stop: stop,
			ready: make(chan struct{}), done: make(chan struct{})}
		d.current = t
		d.signalLocked()
		d.wg.Go(func() {
			defer stop()
			cmd.WaitDelay = time.Second
			writer := &loginOutput{found: func(link string) {
				d.mu.Lock()
				defer d.mu.Unlock()
				t.url = link
				close(t.ready)
			}}
			cmd.Stdout, cmd.Stderr = writer, writer
			err := cmd.Run()
			d.mu.Lock()
			defer d.mu.Unlock()
			t.url = ""
			if task.Err() != nil {
				t.err = task.Err()
			} else if err != nil {
				t.err = errors.New("delegated sign-in did not complete")
			}
			close(t.done)
			d.signalLocked()
		})
	}
	d.mu.Unlock()
	return t, nil
}

func (d *delegatedLogins) wait(ctx context.Context, t *delegatedAttempt) (p.AuthLoginResult, error) {
	if t == nil {
		return p.AuthLoginResult{}, nil
	}
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return p.AuthLoginResult{}, ctx.Err()
	case <-timer.C:
		t.stop()
		return p.AuthLoginResult{}, errors.New("the sign-in app did not provide a browser handoff")
	case <-t.ready:
	case <-t.done:
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return p.AuthLoginResult{Login: t.id, URL: t.url}, t.err
}

func (d *delegatedLogins) cancel(ctx context.Context, id string) (bool, error) {
	d.mu.Lock()
	t := d.current
	d.mu.Unlock()
	if t == nil || t.id != id {
		return false, nil
	}
	t.stop()
	select {
	case <-ctx.Done():
		return true, ctx.Err()
	case <-t.done:
		return true, nil
	}
}

type loginOutput struct {
	line     []byte
	overflow bool
	found    func(string)
}

func (o *loginOutput) Write(data []byte) (int, error) {
	n := len(data)
	for len(data) > 0 && o.found != nil {
		part, rest, newline := bytes.Cut(data, []byte{'\n'})
		if len(o.line)+len(part) > 16<<10 {
			o.overflow = true
		}
		if !o.overflow {
			o.line = append(o.line, part...)
		}
		if newline {
			if !o.overflow {
				for _, word := range strings.Fields(string(o.line)) {
					if delegatedAuthorizationURL(word) {
						o.found(word)
						o.found = nil
						break
					}
				}
			}
			clear(o.line)
			o.line, o.overflow = o.line[:0], false
		}
		data = rest
	}
	return n, nil
}

func delegatedAuthorizationURL(word string) bool {
	u, err := url.Parse(word)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || q.Get("state") == "" && q.Get("code_challenge") == "" {
		return false
	}
	for k, values := range q {
		if len(values) != 1 {
			return false
		}
		switch k {
		case "code":
			if values[0] != "true" {
				return false
			}
		case "access_token", "id_token", "refresh_token", "token", "client_secret", "password", "error", "error_description":
			return false
		}
	}
	return true
}
