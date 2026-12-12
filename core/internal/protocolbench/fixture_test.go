package protocolbench

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

const (
	runID    = "turn-now"
	threadID = "conversation"
	itemID   = "answer"
)

type screen struct {
	next     func() (change, error)
	close    func()
	snapshot *protocol.Snapshot
	bytes    int
	seq      uint64
}

type change struct {
	seq, from uint64
	at        time.Time
	text      string
	item      protocol.ItemID
}

type transport interface {
	publish(time.Time, string, bool)
	open(*uint64) (*screen, error)
	history() (int, int, error)
	stats() bounds
}

type bounds struct{ ring, entries, payload, merges, cuts int }

type journal struct {
	t       testing.TB
	mu      sync.Mutex
	file    *os.File
	ends    []int64
	changed chan struct{}
}

func newJournal(t testing.TB) *journal {
	file, err := os.CreateTemp(t.TempDir(), "run-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	return &journal{t: t, file: file, ends: []int64{0}, changed: make(chan struct{})}
}

func (j *journal) commit(at time.Time, text string, must bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	event := core.Event{Sequence: uint64(len(j.ends)), RunID: runID, Kind: "text_delta", Text: text, Time: at.UTC()}
	if must {
		event.Kind = "message"
		event.Text = ""
		event.Message = &provider.Message{Role: provider.Assistant, Content: text}
	}
	raw, err := json.Marshal(event)
	if err == nil {
		_, err = j.file.Write(append(raw, '\n'))
	}
	if err != nil {
		j.t.Fatal(err)
	}
	j.ends = append(j.ends, j.ends[len(j.ends)-1]+int64(len(raw)+1))
	close(j.changed)
	j.changed = make(chan struct{})
}

func listen(t testing.TB) net.Listener {
	target := t.TempDir()
	parent, err := os.MkdirTemp("/tmp", "pb-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(parent) })
	alias := filepath.Join(parent, "d")
	if err := os.Symlink(target, alias); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(alias, "s"))
	if err != nil {
		t.Fatal(err)
	}
	return socketListener{l}
}

type socketListener struct{ net.Listener }

func (l socketListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if err := c.(*net.UnixConn).SetWriteBuffer(8192); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func dial(ctx context.Context, path string) (net.Conn, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", path)
	if err == nil {
		err = c.SetDeadline(time.Now().Add(150 * time.Second))
		if err != nil {
			c.Close()
		}
	}
	return c, err
}

func pastRun(i int) core.Run {
	id := fmt.Sprintf("turn-%05d", i)
	at := time.Unix(1700000000+int64(i), 0).UTC()
	return core.Run{ID: core.RunID(id), SessionID: threadID, SessionIndex: i + 1, State: core.Completed,
		CreatedAt: at, UpdatedAt: at, Sequence: 3, Request: core.Request{RequestID: id, SessionID: threadID,
			Workspace: "/workspace", Model: "fixture", Prompt: "Summarize this change.", Mode: "work"}}
}

func makeSide(t testing.TB, name string, n int) transport {
	t.Helper()
	if name == "HTTP" {
		return newHTTP(t, n)
	}
	return newRPC(t, n)
}
