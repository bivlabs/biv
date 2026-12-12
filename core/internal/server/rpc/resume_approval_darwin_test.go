package rpc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestResumeFollowsPairedApproval(t *testing.T) {
	ws, trash := matrixDir(t), matrixDir(t)
	t.Setenv("HOME", ws)
	if err := os.WriteFile(filepath.Join(ws, "one"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	defer finish()
	var calls atomic.Int32
	var shift atomic.Int64
	cfg := core.Config{
		Clock: func() time.Time { return time.Now().Add(time.Duration(shift.Load())) },
		BatchTrash: matrixTrash(func(dir *os.File, name string) error {
			if calls.Add(1) == 1 {
				close(entered)
			}
			select {
			case <-release:
			case <-t.Context().Done():
				return t.Context().Err()
			}
			return os.Rename(filepath.Join(dir.Name(), name), filepath.Join(trash, name))
		}),
	}
	m := matrixStart(t, ws, p.Unattended, cfg, provider.ToolCall{
		ID: "batch", Name: "file_batch", Arguments: []byte(`{"targets":[{"source":"one"}]}`),
	})
	q := p.TurnResumeParams{Turn: p.TurnID(m.id), Mode: p.ResumeContinue, RequestKey: "join"}
	var joined p.TurnResumeResult
	events := m.finish(t, func(a p.Approval) {
		review := decisionPeer(t, m.fixture, m.keys.Task.Token)
		pair := invoke[p.ApprovalPairResult](t, review, "approval/pair", p.ApprovalPairParams{Turn: q.Turn, ID: a.ID})
		m.manager = decisionPeer(t, m.fixture, p.PairingResponse(pair.Challenge, ws, m.keys.Management.Token))
		m.decide(t, a, p.DecisionApprove)
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("paired approval did not dispatch its original invocation")
		}

		shift.Store(int64(48 * time.Hour))
		obs := invoke[p.TurnResumeResult](t, m.task, p.TurnResumeMethod, p.TurnResumeParams{Turn: q.Turn, Mode: p.ResumeObserve})
		if obs.State != string(core.Running) || obs.Receipt != nil || obs.Hold == nil ||
			obs.Hold.ID != a.ID || obs.Hold.Disposition != "approved" || !obs.Replay {
			t.Fatalf("committed approval: %+v", obs)
		}
		shift.Store(0)
		m.task.send(t, "join", p.TurnResumeMethod, q)
		finish()
		msg := m.task.recv(t)
		if msg.ID != "join" || msg.Error != nil || json.Unmarshal(msg.Result, &joined) != nil {
			t.Fatal(msg)
		}
	})
	q.RequestKey = "read-again"
	again := invoke[p.TurnResumeResult](t, m.task, p.TurnResumeMethod, q)
	if joined.Turn != q.Turn || joined.Thread == "" || joined.Cut == 0 || !joined.Replay ||
		joined.Receipt == nil || !reflect.DeepEqual(joined, again) || calls.Load() != 1 {
		t.Fatalf("joined=%+v replay=%+v effects=%d", joined, again, calls.Load())
	}
	for _, ev := range events {
		if ev.Kind == "turn_continued" {
			t.Fatalf("resume claimed the approval at %d", ev.Sequence)
		}
	}
}
