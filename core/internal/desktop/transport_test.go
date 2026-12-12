package desktop

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/protocol"
)

func refused(t *testing.T, c net.Conn) {
	t.Helper()
	var b [1]byte
	_, err := c.Read(b[:])
	if !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
		t.Fatalf("expected immediate disconnect, got %q, %v", b, err)
	}
}

func TestDesktopSocketOwnership(t *testing.T) {
	dir := scratch(t)
	path := filepath.Join(dir, "helper.sock")
	must(t, os.WriteFile(path, []byte("keep"), 0600))
	if _, err := Listen(dir); err == nil {
		t.Fatal("replaced regular file")
	}
	body, err := os.ReadFile(path)
	must(t, err)
	if string(body) != "keep" {
		t.Fatal("modified occupied path")
	}
	must(t, os.Remove(path))
	other, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	must(t, err)
	defer other.Close()
	other.SetUnlinkOnClose(false)
	if _, err := Listen(dir); err == nil {
		t.Fatal("replaced live listener")
	}
	must(t, other.Close())
	l, err := Listen(dir)
	must(t, err)
	defer l.Close()
	for _, name := range []string{"helper.sock", "token"} {
		st, err := os.Lstat(filepath.Join(dir, name))
		must(t, err)
		if st.Mode().Perm() != 0600 {
			t.Fatalf("%s permissions %s", name, st.Mode())
		}
	}
}

func TestDesktopRejectUnauthenticatedAndSecondHelper(t *testing.T) {
	ctx, dir, l := session(t)
	for _, bad := range []string{
		`{"jsonrpc":"2.0","id":"1","method":"apps/list","params":{}}`,
		`{"jsonrpc":"2.0","id":"1","method":"helper/hello","params":{"version":1,"token":"wrong"}}`,
	} {
		conn := dial(t, ctx, dir)
		_, err := io.WriteString(conn, bad+"\n")
		must(t, err)
		refused(t, conn)
	}
	var f *fakeHelper
	c := admitProgram(t, ctx, l, func() { f = connectFake(t, ctx, dir) })
	refused(t, dial(t, ctx, dir))
	results := pendingApps(t, ctx, c, f)
	must(t, c.Close())
	next := admitProgram(t, ctx, l, func() { connectFake(t, ctx, dir) })
	if next == c {
		t.Fatal("returned closed client on reconnect")
	}
	expectClosedCalls(t, ctx, results)
}

func TestDesktopPeerDisconnectFailsPendingCalls(t *testing.T) {
	ctx, dir, l := session(t)
	var f *fakeHelper
	c := admitProgram(t, ctx, l, func() { f = connectFake(t, ctx, dir) })
	results := pendingApps(t, ctx, c, f)
	must(t, f.conn.Close())
	expectClosedCalls(t, ctx, results)
}

func TestClientStoppedAfterNotification(t *testing.T) {
	for _, tc := range []struct {
		method string
		want   bool
	}{
		{Stopped, true},
		{Intervened, true},
		{PermissionsChanged, false},
	} {
		t.Run(tc.method, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			conn, peer := net.Pipe()
			defer peer.Close()
			deadline, _ := ctx.Deadline()
			must(t, peer.SetDeadline(deadline))
			c := newClient(conn, Permissions{}, t.TempDir())
			defer c.Close()
			delivered := make(chan Event, 1)
			c.notify = func(e Event) { delivered <- e }
			go c.readLoop(bufio.NewReader(conn))
			if c.Stopped() {
				t.Fatal("fresh client already stopped")
			}
			frame, err := protocol.Encode(protocol.Message{Method: tc.method, Params: []byte(`{}`)})
			must(t, err)
			_, err = peer.Write(frame)
			must(t, err)
			select {
			case event := <-delivered:
				if event.Method != tc.method {
					t.Fatalf("got notification %q, want %q", event.Method, tc.method)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if got := c.Stopped(); got != tc.want {
				t.Fatalf("Stopped() after %s = %t, want %t", tc.method, got, tc.want)
			}
		})
	}
}

func pendingApps(t *testing.T, ctx context.Context, c *Client, f *fakeHelper) <-chan error {
	t.Helper()
	results := make(chan error, 2)
	for range 2 {
		go func() { _, err := c.Apps(ctx); results <- err }()
		_, err := f.r.ReadBytes('\n')
		must(t, err)
	}
	return results
}

func expectClosedCalls(t *testing.T, ctx context.Context, results <-chan error) {
	t.Helper()
	for range 2 {
		select {
		case err := <-results:
			if !errors.Is(err, net.ErrClosed) {
				t.Fatalf("pending result: %v", err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestDesktopFramesIncludeLFInCap(t *testing.T) {
	frame := []byte(`{"jsonrpc":"2.0","id":"cap","result":{}}`)
	maximum := append(bytes.Clone(frame), bytes.Repeat([]byte(" "), protocol.MaxMessageBytes-len(frame)-1)...)
	for _, tc := range []struct {
		wire []byte
		ok   bool
	}{
		{append(bytes.Clone(maximum), '\n'), true},
		{append(bytes.Clone(maximum), ' ', '\n'), false},
		{frame, false}, {[]byte("[]\n"), false}, {append(bytes.Clone(frame), append(frame, '\n')...), false},
	} {
		_, err := readMessage(bufio.NewReaderSize(bytes.NewReader(tc.wire), protocol.MaxMessageBytes))
		if (err == nil) != tc.ok {
			t.Fatalf("read %d bytes: %v", len(tc.wire), err)
		}
	}
}

func TestDesktopCallsCancelAndRouteRepliesByID(t *testing.T) {
	ctx, dir, l := session(t)
	var f *fakeHelper
	c := admitProgram(t, ctx, l, func() { f = connectFake(t, ctx, dir) })
	call := func(ctx context.Context) <-chan error {
		ch := make(chan error, 1)
		go func() { _, err := c.Apps(ctx); ch <- err }()
		_, err := f.r.ReadBytes('\n')
		must(t, err)
		return ch
	}
	receive := func(ch <-chan error) error {
		select {
		case err := <-ch:
			return err
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return nil
		}
	}
	early, cancel := context.WithCancel(ctx)
	defer cancel()
	first := call(early)
	cancel()
	if err := receive(first); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
	second, third := call(ctx), call(ctx)
	_, err := io.WriteString(f.conn, `{"jsonrpc":"2.0","id":"3","error":{"code":-32001,"message":"stopped"}}`+"\n"+
		`{"jsonrpc":"2.0","id":"1","result":{"apps":[]}}`+"\n"+`{"jsonrpc":"2.0","id":"2","result":{"apps":[]}}`+"\n")
	must(t, err)
	if err := receive(third); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("remote fault: %v", err)
	}
	must(t, receive(second))
	if _, err := c.Act(ctx, Action{Text: strings.Repeat("x", protocol.MaxMessageBytes)}); err == nil {
		t.Fatal("oversized request did not fail")
	}
}

func TestDesktopCloseInterruptsPartialHello(t *testing.T) {
	ctx, dir, l := session(t)
	conn := dial(t, ctx, dir)
	_, err := io.WriteString(conn, "{")
	must(t, err)
	must(t, l.Close())
	refused(t, conn)
	wait, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if _, err := l.Client(wait); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("wait after close: %v", err)
	}
}

func TestDesktopResolveRequiresFieldSecurity(t *testing.T) {
	ctx, dir, l := session(t)
	var f *fakeHelper
	c := admitProgram(t, ctx, l, func() { f = connectFake(t, ctx, dir) })
	for _, tc := range []struct {
		reply  string
		secure bool
		ok     bool
	}{
		{`{"bundle_id":"example.notes"}`, false, false},
		{`{"bundle_id":"example.notes","secure_field":true}`, true, true},
	} {
		type resolved struct {
			target Target
			err    error
		}
		done := make(chan resolved, 1)
		go func() {
			target, err := c.Resolve(ctx, Action{App: "example.notes", Action: Focus, Ref: "b1"})
			done <- resolved{target, err}
		}()
		line, err := f.r.ReadBytes('\n')
		must(t, err)
		msg, fault := protocol.Decode(line)
		if fault != nil {
			t.Fatal(fault)
		}
		reply, err := protocol.Encode(protocol.Message{ID: msg.ID, Result: []byte(tc.reply)})
		must(t, err)
		_, err = f.conn.Write(reply)
		must(t, err)
		select {
		case r := <-done:
			if (r.err == nil) != tc.ok || r.target.SecureField != tc.secure {
				t.Fatalf("resolve: %+v, %v", r.target, r.err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
