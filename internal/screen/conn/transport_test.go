package conn

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
)

type peer struct {
	net.Conn
	r *bufio.Reader
}

func (e peer) read(t *testing.T) p.Message {
	t.Helper()
	b, err := e.r.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	m, fault := p.Decode(b)
	if fault != nil {
		t.Fatal(fault)
	}
	return m
}
func (e peer) send(t *testing.T, m p.Message) {
	t.Helper()
	b, err := p.Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Write(b); err != nil {
		t.Fatal(err)
	}
}

func pipe(t *testing.T) (context.Context, *Client, peer) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	a, b := net.Pipe()
	w := newWire(ctx, a)
	c := &Client{current: w, events: make(chan Event, 64)}
	done := make(chan error, 1)
	go func() { done <- c.receive(w, &p.AttachParams{}) }()
	context.AfterFunc(ctx, func() { b.Close() })
	t.Cleanup(func() { cancel(); b.Close(); <-done })
	return ctx, c, peer{b, bufio.NewReader(b)}
}

func TestInterleavedRepliesAndCancelledSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, c, e := pipe(t)
		var ids []string
		var replies []chan outcome
		short, cancel := context.WithCancel(ctx)
		defer cancel()
		for i := range 8 {
			ch := make(chan outcome, 1)
			requestCtx := ctx
			if i == 0 {
				requestCtx = short
			}
			go func() { v, err := c.ListThreads(requestCtx, p.ThreadListParams{}); ch <- outcome{v, err} }()
			m := e.read(t)
			ids = append(ids, m.ID)
			replies = append(replies, ch)
		}
		cancel()
		m := e.read(t)
		if m.Method != "request/cancel" || unmarshal[p.CancelParams](t, m.Params).ID != ids[0] {
			t.Fatal("wrong cancellation")
		}
		if r := take(t, ctx, replies[0]); !errors.Is(r.err, context.Canceled) {
			t.Fatal(r)
		}
		_, err := c.ListThreads(ctx, p.ThreadListParams{})
		var fault *p.Error
		if !errors.As(err, &fault) || fault.Data == nil || fault.Data.Kind != p.ErrLimitReached {
			t.Fatalf("ninth pending request: %v", err)
		}
		for i := 7; i >= 0; i-- {
			e.send(t, p.Message{Method: "request/progress", Params: raw(t, p.ProgressParams{Change: p.Change{Seq: uint64(8 - i)}, Token: ids[i]})})
			e.send(t, p.Message{ID: ids[i], Result: raw(t, p.ThreadListResult{Next: ids[i]})})
			if i != 0 {
				r := take(t, ctx, replies[i])
				if r.err != nil || r.value.(p.ThreadListResult).Next != ids[i] {
					t.Fatalf("wrong reply: %+v", r)
				}
			}
		}
		for i := 7; i >= 0; i-- {
			event := take(t, ctx, c.Events())
			if v := unmarshal[p.ProgressParams](t, event.Notification.Params); v.Token != ids[i] {
				t.Fatal("reordered notification")
			}
		}
	})
}

func TestReadBlobStreamsUntilExactEOF(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, c, e := pipe(t)
		var out bytes.Buffer
		finished := make(chan error, 1)
		go func() { finished <- c.ReadBlob(ctx, "blob:x", &out) }()
		for i, chunk := range []string{"ab", "cde"} {
			m := e.read(t)
			req := unmarshal[p.BlobReadParams](t, m.Params)
			if req.Blob != "blob:x" || req.Offset != int64(i*2) || req.Length <= 0 || req.Length > 256<<10 {
				t.Fatalf("wrong chunk request %+v", req)
			}
			e.send(t, p.Message{ID: m.ID, Result: raw(t, p.BlobReadResult{Data: []byte(chunk), Size: 5, EOF: i == 1})})
		}
		if err := take(t, ctx, finished); err != nil || out.String() != "abcde" {
			t.Fatalf("read %q: %v", out.String(), err)
		}
	})
}

func TestFolderStopCallUsesAuthenticatedWire(t *testing.T) {
	ctx, c, peer := pipe(t)
	q := p.FolderStopParams{Workspace: "/fixture", RequestKey: "stop"}
	end := make(chan outcome, 1)
	go func() {
		r, err := c.StopFolder(ctx, q)
		end <- outcome{r, err}
	}()
	m := peer.read(t)
	if m.Method != p.FolderStopMethod || unmarshal[p.FolderStopParams](t, m.Params) != q {
		t.Fatal(m.Method, string(m.Params))
	}
	peer.send(t, p.Message{ID: m.ID, Result: raw(t, p.FolderStopResult{StoppedCount: 2})})
	if got := take(t, ctx, end); got.err != nil || got.value.(p.FolderStopResult).StoppedCount != 2 {
		t.Fatal(got)
	}
}

func TestFrameLimitIncludesNewlineAndRejectsUnterminatedFrames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		base := `{"jsonrpc":"2.0","method":"n","params":"` + `"}`
		for _, n := range []int{p.MaxMessageBytes, p.MaxMessageBytes + 1, 99} {
			a, b := net.Pipe()
			w := newWire(ctx, a)
			frame := base[:len(base)-2] + strings.Repeat("x", n-len(base)-1) + `"}`
			if n != 99 {
				frame += "\n"
			}
			done := make(chan struct{})
			go func() { defer close(done); defer b.Close(); b.Write([]byte(frame)) }()
			_, err := w.read()
			w.close()
			<-done
			if (err == nil) != (n == p.MaxMessageBytes) {
				t.Fatalf("length %d: %v", n, err)
			}
		}
	})
}

func TestAccountsUsesManagementCredentialAndNoSubscription(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		a, b := net.Pipe()
		defer b.Close()
		cfg := Config{Socket: filepath.Join(t.TempDir(), "core-rpc.sock"), Dial: func(context.Context, string, string) (net.Conn, error) { return a, nil }}
		path := credential(t, cfg.Socket, "separate-management-token")
		ch := make(chan error, 1)
		go func() {
			c, err := OpenAccounts(ctx, cfg, path)
			if err == nil {
				c.Close()
			}
			ch <- err
		}()
		e := peer{b, bufio.NewReader(b)}
		m := e.read(t)
		h := unmarshal[p.InitializeParams](t, m.Params)
		if m.Method != "session/initialize" || h.Credential != "separate-management-token" || h.Features == nil || len(h.Features) != 0 {
			t.Fatal("wrong management handshake")
		}
		e.send(t, p.Message{ID: m.ID, Result: raw(t, p.InitializeResult{Protocol: Version, Features: h.Features, Incarnation: "test"})})
		if err := take(t, ctx, ch); err != nil {
			t.Fatal(err)
		}
		if line, err := e.r.ReadBytes('\n'); err == nil || len(line) != 0 {
			t.Fatal("management connection sent further traffic")
		}
	})
}
