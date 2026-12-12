package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestFollowUpRecoveryFindsAdmittedRunBeforeAnyReplay(t *testing.T) {
	started := make(chan struct{})
	var bCalls, cCalls atomic.Int32
	adapter := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		switch latestUser(in) {
		case "B":
			bCalls.Add(1)
			close(started)
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		case "C":
			cCalls.Add(1)
		}
		return provider.Turn{Text: "done"}, nil
	}}
	directory := t.TempDir()
	config := core.Config{Directory: directory, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if engine != nil {
			if err := engine.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	input := request(t)
	input.Prompt = "A"
	first, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, first.ID)
	key := core.QueueKey{Workspace: input.Workspace, SessionID: first.SessionID}
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "pause", Action: "pause"})
	var original core.QueueChange
	for _, id := range []string{"B", "C"} {
		next := input
		next.RequestID, next.SessionID, next.Prompt = id, first.SessionID, id
		event := mutateQueue(t, engine, key, core.QueueChange{RequestID: "add-" + id, Action: "add", Request: &next})
		if id == "B" {
			original = *event.Change
		}
		waitQueue(t, engine, key, func(v core.QueueView) bool { return strings.HasPrefix(v.Hold, "paused:") })
	}
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "resume", Action: "resume"})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine = nil
	files, err := os.ReadDir(filepath.Join(directory, "queues"))
	if err != nil || len(files) != 1 {
		t.Fatalf("queue journal: %v %v", files, err)
	}
	path := filepath.Join(directory, "queues", files[0].Name())
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var kept []byte
	found := false
	for _, line := range bytes.SplitAfter(data, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var event core.QueueEvent
		if err := json.Unmarshal(line, &event); err != nil {
			t.Fatal(err)
		}
		if event.Change != nil && event.Change.RequestID == "add-B" {
			line = append(append([]byte(nil), bytes.TrimSuffix(line, []byte("}\n"))...), []byte(`,"future":{"integer":9007199254740993}}`+"\n")...)
		}
		kept = append(kept, line...)
		if event.Progress != nil && event.Progress.ItemID == "B" && event.Progress.State == "submitting" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("no durable admission intent")
	}
	if err := os.WriteFile(path, kept, 0600); err != nil {
		t.Fatal(err)
	}
	reopened, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	engine = reopened
	view := waitQueue(t, engine, key, func(v core.QueueView) bool {
		return v.Policy.Paused && queueItemState(v, "B") == "cancelled" && v.Hold != ""
	})
	if queueItemState(view, "C") != "waiting" || bCalls.Load() != 1 || cCalls.Load() != 0 {
		t.Fatal("restart replayed admitted work or advanced past cancellation")
	}
	receipt, err := engine.ChangeQueue(t.Context(), original)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(receipt)
	if err != nil || !bytes.Contains(raw, []byte(`"integer":9007199254740993`)) {
		t.Fatalf("original queue receipt lost unknown fields: %s %v", raw, err)
	}
	mutateQueue(t, engine, key, core.QueueChange{RequestID: "resume-after-cancel", Action: "resume"})
	waitQueue(t, engine, key, func(v core.QueueView) bool { return queueItemState(v, "C") == "completed" })
	if bCalls.Load() != 1 || cCalls.Load() != 1 {
		t.Fatal("explicit resume replayed the cancelled run")
	}
	if _, _, _, err := engine.Queue(core.QueueKey{Workspace: key.Workspace, SessionID: "missing"}, 0); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("unknown session queue accepted: %v", err)
	}
}
