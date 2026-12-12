package desktoptools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/protocol"
)

type peer struct {
	dir                     string
	l                       *desktop.Listener
	p                       desktop.Permissions
	hosts                   []desktop.App
	replies                 map[string]json.RawMessage
	png                     []byte
	mu                      sync.Mutex
	calls                   []string
	event, label, nextLabel string
	opened                  chan struct{}
	onResolve               func()
	wg                      sync.WaitGroup
	dragged                 []desktop.Drag
	dragReplies             []json.RawMessage
	fail                    map[string]*protocol.Error
}

func newPeer(t *testing.T, p desktop.Permissions) *peer {
	t.Helper()
	dir, err := os.MkdirTemp("/private/tmp", "biv-h-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return peerAt(t, p, dir)
}

func peerAt(t *testing.T, p desktop.Permissions, dir string) *peer {
	t.Helper()
	l, err := desktop.Listen(filepath.Join(dir, "helper"))
	if err != nil {
		t.Fatal(err)
	}
	h := &peer{dir: dir, l: l, p: p, hosts: []desktop.App{{BundleID: "example.host", Name: "Host"}}, replies: make(map[string]json.RawMessage)}
	t.Cleanup(func() {
		if err := l.Close(); err != nil {
			t.Error(err)
		}
		h.wg.Wait()
	})
	body, err := os.ReadFile("../testdata/contract/basic.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	drag, err := os.ReadFile("../testdata/contract/drag.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	method := ""
	for _, line := range bytes.Split(bytes.Join([][]byte{bytes.TrimSpace(body), bytes.TrimSpace(drag)}, []byte("\n")), []byte("\n")) {
		var m protocol.Message
		if err = json.Unmarshal(line, &m); err != nil {
			t.Fatal(err)
		}
		if m.Method != "" {
			method = m.Method
		} else {
			h.replies[method] = m.Result
		}
	}
	data, err := os.ReadFile("../testdata/contract/window.png.hex")
	if err != nil {
		t.Fatal(err)
	}
	h.png, err = hex.DecodeString(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *peer) Ensure(ctx context.Context) (*desktop.Client, error) {
	if c := h.l.Current(); c != nil {
		return c, nil
	}
	wait, stop := h.l.Await()
	defer stop()
	dir := filepath.Join(h.dir, "helper")
	token, err := os.ReadFile(filepath.Join(dir, "token"))
	if err != nil {
		return nil, err
	}
	conn, err := new(net.Dialer).DialContext(ctx, "unix", filepath.Join(dir, "helper.sock"))
	if err != nil {
		return nil, err
	}
	d, _ := ctx.Deadline()
	if err = conn.SetDeadline(d); err != nil {
		conn.Close()
		return nil, err
	}
	h.mu.Lock()
	params, err := json.Marshal(desktop.Hello{Token: string(token), Version: desktop.Version, Permissions: h.p, Hosts: h.hosts})
	h.mu.Unlock()
	if err != nil {
		conn.Close()
		return nil, err
	}
	e := json.NewEncoder(conn)
	dec := json.NewDecoder(bufio.NewReader(conn))
	if err = e.Encode(protocol.Message{JSONRPC: "2.0", ID: "hello", Method: desktop.HelloMethod, Params: params}); err != nil {
		conn.Close()
		return nil, err
	}
	var ack protocol.Message
	if err = dec.Decode(&ack); err != nil {
		conn.Close()
		return nil, err
	}
	h.wg.Go(func() {
		defer conn.Close()
		for {
			var req protocol.Message
			if dec.Decode(&req) != nil {
				return
			}
			out, fail, ev, err := h.respond(req)
			if err != nil {
				return
			}
			if ev.Method != "" && e.Encode(ev) != nil {
				return
			}
			if fail != nil {
				out = nil
			}
			if e.Encode(protocol.Message{JSONRPC: "2.0", ID: req.ID, Result: out, Error: fail}) != nil {
				return
			}
		}
	})
	return wait(ctx)
}

func (h *peer) respond(req protocol.Message) (json.RawMessage, *protocol.Error, protocol.Message, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ev := protocol.Message{JSONRPC: "2.0", Params: json.RawMessage(`{}`)}
	out, ok := h.replies[req.Method]
	if !ok {
		return nil, nil, ev, errors.New("unexpected method")
	}
	name := req.Method
	var err error
	switch req.Method {
	case desktop.DragResolveMethod, desktop.DragMethod:
		var d desktop.Drag
		if err = json.Unmarshal(req.Params, &d); err != nil {
			return nil, nil, ev, err
		}
		h.dragged = append(h.dragged, d)
		if req.Method == desktop.DragMethod {
			ev.Method, h.event = h.event, ""
		} else if len(h.dragReplies) > 0 {
			out, h.dragReplies = h.dragReplies[0], h.dragReplies[1:]
		}
	case desktop.PermissionsMethod:
		var open desktop.OpenPermission
		if err = json.Unmarshal(req.Params, &open); err != nil {
			return nil, nil, ev, err
		}
		name += ":" + string(open.Pane)
		if h.opened != nil {
			close(h.opened)
		} else {
			if open.Pane == desktop.Accessibility {
				h.p.Accessibility = true
			} else {
				h.p.ScreenRecording = true
			}
			ev.Method = desktop.PermissionsChanged
			ev.Params, err = json.Marshal(h.p)
		}
	case desktop.ObserveMethod:
		err = os.WriteFile(filepath.Join(h.dir, "helper", "shots", "window.png"), h.png, 0600)
	case desktop.ActMethod:
		ev.Method, h.event = h.event, ""
	case desktop.ResolveMethod:
		if h.onResolve != nil {
			h.onResolve()
		}
		if h.label != "" {
			var target desktop.Target
			if err = json.Unmarshal(out, &target); err != nil {
				return nil, nil, ev, err
			}
			target.Description = h.label
			out, err = json.Marshal(target)
		}
		if h.nextLabel != "" {
			h.label, h.nextLabel = h.nextLabel, ""
		}
	}
	h.calls = append(h.calls, name)
	return out, h.fail[req.Method], ev, err
}

func (h *peer) history() string { h.mu.Lock(); defer h.mu.Unlock(); return fmt.Sprint(h.calls) }

func limited(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}
