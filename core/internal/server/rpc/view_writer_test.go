package rpc

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	p "github.com/bivlabs/biv/core/protocol"
)

func streamFixture(t *testing.T) (screenFixture, *View) {
	t.Helper()
	f := newScreens(t)
	v := newView(f.server.incarnation, nil)
	if err := f.server.Register("session/attach", v.attach); err != nil {
		t.Fatal(err)
	}
	return f, v
}

func waitWriter(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("writer did not reach the expected boundary")
	}
}

func subscribers(v *View) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.screens)
}

func TestWriterFencesStreamOnSuccessfulReply(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "activate"
		if fail {
			name = "failed-write"
		}
		t.Run(name, func(t *testing.T) {
			f, v := streamFixture(t)
			entered, release := make(chan struct{}), make(chan struct{})
			peer := f.dial(t, func(m p.Message, closed <-chan struct{}) error {
				if m.ID == "attach-id" {
					close(entered)
					select {
					case <-release:
					case <-closed:
						return io.ErrClosedPipe
					}
					if fail {
						return io.ErrClosedPipe
					}
				}
				return nil
			})
			peer.send(t, "attach-id", "session/attach", p.AttachParams{})
			waitWriter(t, entered)
			v.mu.Lock()
			pending := len(v.screens)
			err := v.publishLocked("thread/updated", p.ThreadUpdated{Change: p.Change{Seq: 1}}, nil)
			v.mu.Unlock()
			if pending != 1 || err != nil {
				t.Fatalf("attach cut lost before write: %d / %v", pending, err)
			}
			close(release)
			if fail {
				waitWriter(t, peer.done)
				peer.eof(t)
				if subscribers(v) != 0 {
					t.Fatal("failed reply retained stream")
				}
				return
			}
			reply := peer.recv(t)
			var cut p.AttachResult
			if reply.ID != "attach-id" || json.Unmarshal(reply.Result, &cut) != nil || cut.Mode != p.AttachSnapshot || cut.Seq != 0 {
				t.Fatalf("wrong first frame: %+v", reply)
			}
			if got := peer.recv(t); got.Method != "thread/updated" || changeSeq(t, got) != 1 {
				t.Fatal("queued notification did not follow reply")
			}
		})
	}
}

func TestWriterReplacementCloseAndRevocation(t *testing.T) {
	for _, name := range []string{"close", "revoke"} {
		t.Run(name, func(t *testing.T) {
			f, v := streamFixture(t)
			operator, err := f.server.store.Authenticate(f.token)
			if err != nil {
				t.Fatal(err)
			}
			issued, err := f.server.store.SetupClient(operator, "writer-test")
			if err != nil {
				t.Fatal(err)
			}
			f.token = issued.Task.Token
			peer := f.dial(t, nil)
			peer.attach(t, p.AttachParams{})
			v.mu.Lock()
			var old *subscription
			for s := range v.screens {
				old = s
			}
			v.mu.Unlock()
			if old == nil {
				t.Fatal("first attach has no stream")
			}
			peer.attach(t, p.AttachParams{})
			peer.barrier(t)
			v.mu.Lock()
			replaced := len(v.screens) == 1 && old.closed
			v.mu.Unlock()
			if !replaced {
				t.Fatal("replacement did not retire exactly the first stream")
			}
			if name == "revoke" {
				if err := f.server.store.Revoke(operator, issued.Task.Client.ID); err != nil {
					t.Fatal(err)
				}
				peer.eof(t)
			} else if err := peer.Close(); err != nil {
				t.Fatal(err)
			}
			waitWriter(t, peer.done)
			if subscribers(v) != 0 {
				t.Fatalf("%s retained stream", name)
			}
		})
	}
}

func (peer viewPeer) barrier(t *testing.T) {
	t.Helper()
	peer.send(t, "barrier", "unregistered", p.Empty{})
	m := peer.recv(t)
	if m.ID != "barrier" || m.Error == nil || m.Error.Code != p.CodeMethodNotFound {
		t.Fatalf("unexpected frame before barrier: %+v", m)
	}
}

func TestWriterCancelsPendingAttachBeforeReply(t *testing.T) {
	f := newScreens(t)
	v := newView(f.server.incarnation, nil)
	offered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	if err := f.server.Register("session/attach", func(ctx context.Context, caller control.Principal, raw json.RawMessage) (json.RawMessage, *p.Error) {
		data, fault := v.attach(ctx, caller, raw)
		close(offered)
		<-release
		return data, fault
	}); err != nil {
		t.Fatal(err)
	}
	peer := f.dial(t, nil)
	peer.send(t, "cancel-me", "session/attach", p.AttachParams{})
	waitWriter(t, offered)
	if subscribers(v) != 1 {
		t.Fatal("missing pending subscription")
	}
	peer.send(t, "", "request/cancel", p.CancelParams{ID: "cancel-me"})
	peer.barrier(t)
	if subscribers(v) != 0 {
		t.Fatal("cancel left a pending stream while the worker was still finishing")
	}
	release <- struct{}{}
	m := peer.recv(t)
	if m.ID != "cancel-me" || m.Result != nil || m.Error == nil || m.Error.Data == nil || m.Error.Data.Kind != p.ErrCancelled {
		t.Fatalf("cancel did not win: %+v", m)
	}
	peer.barrier(t)
	if subscribers(v) != 0 {
		t.Fatal("cancelled reply activated a stream")
	}
}
