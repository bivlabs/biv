package rpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	p "github.com/bivlabs/biv/core/protocol"
)

type screenFixture struct {
	server *Server
	token  string
}

func newScreens(t *testing.T) screenFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "control")
	if err := control.Initialize(path); err != nil {
		t.Fatal(err)
	}
	store, err := control.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	token, err := control.ReadOperatorToken(path)
	if err != nil {
		t.Fatal(err)
	}
	return screenFixture{New(store, "fixture-start"), token}
}

type beforeWrite func(p.Message, <-chan struct{}) error

type instrumentedConn struct {
	net.Conn
	before beforeWrite
	closed chan struct{}
}

func (c *instrumentedConn) Write(b []byte) (int, error) {
	m, fault := p.Decode(b)
	if fault != nil {
		return 0, fault
	}
	if err := c.before(m, c.closed); err != nil {
		return 0, err
	}
	return c.Conn.Write(b)
}
func (c *instrumentedConn) Close() error {
	close(c.closed)
	return c.Conn.Close()
}
func holdNotifications(gate <-chan struct{}) beforeWrite {
	return func(m p.Message, closed <-chan struct{}) error {
		if m.Kind() == p.KindNotification {
			select {
			case <-gate:
			case <-closed:
				return net.ErrClosed
			}
		}
		return nil
	}
}

type viewPeer struct {
	net.Conn
	r    *bufio.Reader
	done <-chan struct{}
}

func (f screenFixture) dial(t *testing.T, before beforeWrite) viewPeer {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "biv-view-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	addr := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, err := net.Dial("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	back, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	if before != nil {
		back = &instrumentedConn{back, before, make(chan struct{})}
	}
	done := make(chan struct{})
	go func() { defer close(done); f.server.connection(ctx, back) }()
	t.Cleanup(func() { cancel(); c.Close(); <-done })
	if err := c.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}
	peer := viewPeer{c, bufio.NewReader(c), done}
	peer.send(t, "init", "session/initialize", p.InitializeParams{Protocol: p.Version, Credential: f.token})
	if m := peer.recv(t); m.ID != "init" || m.Error != nil {
		t.Fatalf("initialize: %+v", m)
	}
	return peer
}
func (c viewPeer) send(t *testing.T, id, method string, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	line, err := p.Encode(p.Message{ID: id, Method: method, Params: raw})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Write(line); err != nil {
		t.Fatal(err)
	}
}
func (c viewPeer) recv(t *testing.T) p.Message {
	t.Helper()
	line, err := c.r.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	m, fault := p.Decode(line)
	if fault != nil {
		t.Fatal(fault)
	}
	return m
}
func (c viewPeer) attach(t *testing.T, a p.AttachParams) p.AttachResult {
	t.Helper()
	c.send(t, "cut", "session/attach", a)
	m := c.recv(t)
	var r p.AttachResult
	if m.ID != "cut" || m.Error != nil || json.Unmarshal(m.Result, &r) != nil {
		t.Fatalf("attach: %+v", m)
	}
	return r
}
func (c viewPeer) eof(t *testing.T) {
	t.Helper()
	if _, err := c.r.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("want disconnected socket, got %v", err)
	}
}
