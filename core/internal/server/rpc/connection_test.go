package rpc_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/server/rpc"
	"github.com/bivlabs/biv/core/protocol"
)

type fixture struct {
	ctx      context.Context
	stop     context.CancelFunc
	store    *control.Store
	operator control.Principal
	issued   control.Issued
	socket   string
}

func serve(t *testing.T, handler rpc.Handler) fixture {
	t.Helper()
	dir, err := os.MkdirTemp("/private/tmp", "biv-rpc-")
	if errors.Is(err, os.ErrNotExist) {
		dir, err = os.MkdirTemp("/tmp", "biv-rpc-")
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	path := filepath.Join(dir, "control")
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
	operator, err := store.Authenticate(token)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := store.SetupClient(operator, "screen")
	if err != nil {
		t.Fatal(err)
	}
	socket := rpc.Socket(dir)
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := rpc.New(store, "test-start")
	if handler != nil {
		if err := server.Register("thread/export", handler); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	run, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- server.Serve(run, ln) }()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("RPC workers did not stop")
		}
	})
	return fixture{ctx, stop, store, operator, issued.Task, socket}
}

type peer struct {
	net.Conn
	r *bufio.Reader
}

func (f fixture) dial(t *testing.T) peer {
	t.Helper()
	c, err := new(net.Dialer).DialContext(f.ctx, "unix", f.socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	d, _ := f.ctx.Deadline()
	if err := c.SetDeadline(d); err != nil {
		t.Fatal(err)
	}
	return peer{c, bufio.NewReader(c)}
}

func (c peer) send(t *testing.T, id, method string, params any) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	line, err := protocol.Encode(protocol.Message{ID: id, Method: method, Params: raw})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write(line); err != nil {
		t.Fatal(err)
	}
}

func (c peer) receive(t *testing.T) protocol.Message {
	t.Helper()
	line, err := c.r.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var m protocol.Message
	if err := json.Unmarshal(line, &m); err != nil || m.JSONRPC != "2.0" {
		t.Fatal("invalid response envelope")
	}
	if m.ID != "" {
		if _, fault := protocol.Decode(line); fault != nil {
			t.Fatal(fault)
		}
	}
	return m
}

func (c peer) closed(t *testing.T) {
	t.Helper()
	if _, err := c.r.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("want closed connection, got %v", err)
	}
}

func (c peer) initialize(t *testing.T, token, version string) protocol.Message {
	t.Helper()
	c.send(t, "hello", "session/initialize", protocol.InitializeParams{Protocol: version, Credential: token, Features: protocol.Features, Client: protocol.ClientInfo{Name: "screen", Version: "1"}})
	m := c.receive(t)
	if m.ID != "hello" {
		t.Fatal("wrong handshake ID")
	}
	return m
}

func (f fixture) owner(t *testing.T) peer {
	t.Helper()
	c := f.dial(t)
	m := c.initialize(t, f.issued.Token, protocol.Version)
	var got protocol.InitializeResult
	if m.Error != nil || json.Unmarshal(m.Result, &got) != nil || got.Protocol != protocol.Version || got.Engine.Version == "" || got.Incarnation != "test-start" || got.Features == nil || len(got.Features) != 0 || bytes.Contains(m.Result, []byte(f.issued.Token)) {
		t.Fatal("incorrect initialization result")
	}
	return c
}

func TestHandshakeAuthority(t *testing.T) {
	f := serve(t, nil)
	scoped, release, err := f.store.IssuePolicy(filepath.Dir(f.socket), "goal-1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for _, tc := range []struct {
		name, token, version string
		kind                 protocol.ErrorKind
	}{{"missing", "", protocol.Version, ""}, {"wrong", "not-a-capability", protocol.Version, ""}, {"scope", scoped.Token, protocol.Version, ""}, {"version", f.issued.Token, "future", protocol.ErrUnsupportedVersion}} {
		t.Run(tc.name, func(t *testing.T) {
			c := f.dial(t)
			m := c.initialize(t, tc.token, tc.version)
			if m.Error == nil || m.Error.Code != protocol.CodeBiv {
				t.Fatal("expected refusal")
			}
			if tc.name == "scope" && !strings.Contains(m.Error.Message, "HTTP") {
				t.Fatal("missing guidance to use HTTP")
			}
			if tc.kind != "" && (m.Error.Data == nil || m.Error.Data.Kind != tc.kind) {
				t.Fatal("missing error kind")
			}
			b, err := json.Marshal(m)
			if err != nil || tc.token != "" && bytes.Contains(b, []byte(tc.token)) {
				t.Fatal("error exposed credential")
			}
			c.closed(t)
		})
	}
	c := f.owner(t)
	if err := f.store.Revoke(f.operator, f.issued.Client.ID); err != nil {
		t.Fatal(err)
	}
	c.closed(t)
	c = f.dial(t)
	m := c.initialize(t, f.issued.Token, protocol.Version)
	if m.Error == nil || m.Error.Code != protocol.CodeBiv {
		t.Fatal("revoked credential was admitted")
	}
	c.closed(t)
}

func TestFirstFrameAndFramingLimit(t *testing.T) {
	f := serve(t, nil)
	for _, tc := range []struct{ name, line, id string }{
		{"not-initialized", `{"jsonrpc":"2.0","id":"early","method":"thread/list"}` + "\n", "early"},
		{"batch", "[]\n", ""},
		{"oversized", strings.Repeat(" ", protocol.MaxMessageBytes), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := f.dial(t)
			if _, err := io.WriteString(c, tc.line); err != nil {
				t.Fatal(err)
			}
			m := c.receive(t)
			if m.Error == nil || m.Error.Code != protocol.CodeInvalidRequest || m.ID != tc.id {
				t.Fatal("bad first frame not refused")
			}
			c.closed(t)
		})
	}
	c := f.owner(t)
	line := `{"jsonrpc":"2.0","id":"bound","method":"not/implemented"}`
	if _, err := io.WriteString(c, line+strings.Repeat(" ", protocol.MaxMessageBytes-1-len(line))+"\n"); err != nil {
		t.Fatal(err)
	}
	m := c.receive(t)
	if m.ID != "bound" || m.Error == nil || m.Error.Code != protocol.CodeMethodNotFound {
		t.Fatal("valid maximum-size request did not reach dispatch")
	}
}

func TestLiveRequests(t *testing.T) {
	for _, operation := range []string{"cancel", "duplicate", "shutdown"} {
		t.Run(operation, func(t *testing.T) {
			started, ended := make(chan struct{}), make(chan struct{})
			f := serve(t, func(ctx context.Context, p control.Principal, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
				if !p.HasGrant("read") {
					t.Error("handler did not receive authenticated caller")
				}
				close(started)
				<-ctx.Done()
				close(ended)
				return json.RawMessage(`{}`), nil
			})
			c := f.owner(t)
			c.send(t, "job", "thread/export", protocol.Empty{})
			select {
			case <-started:
			case <-f.ctx.Done():
				t.Fatal("handler did not start")
			}
			switch operation {
			case "cancel":
				c.send(t, "", "request/cancel", protocol.CancelParams{ID: "job"})
				m := c.receive(t)
				if m.ID != "job" || m.Result != nil || m.Error == nil || m.Error.Code != protocol.CodeBiv || m.Error.Data == nil || m.Error.Data.Kind != protocol.ErrCancelled {
					t.Fatal("missing typed cancellation on original ID")
				}
				c.send(t, "job", "unknown", protocol.Empty{})
				m = c.receive(t)
				if m.Error == nil || m.Error.Code != protocol.CodeMethodNotFound {
					t.Fatal("completed ID cannot be reused")
				}
			case "duplicate":
				c.send(t, "job", "thread/export", protocol.Empty{})
				m := c.receive(t)
				if m.ID != "job" || m.Error == nil || m.Error.Code != protocol.CodeInvalidRequest {
					t.Fatal("duplicate was not refused")
				}
				c.closed(t)
			case "shutdown":
				pending := f.dial(t)
				f.stop()
				c.closed(t)
				pending.closed(t)
			}
			select {
			case <-ended:
			case <-f.ctx.Done():
				t.Fatal("handler did not stop")
			}
		})
	}
}
