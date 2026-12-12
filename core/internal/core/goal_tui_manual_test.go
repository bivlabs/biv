//go:build tui_manual

package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestManualGoalMemoryTUI(t *testing.T) {
	directory, err := os.MkdirTemp("/tmp", "goal-ui-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	var calls atomic.Int32
	adapter := backend{func(context.Context, provider.Input) (provider.Turn, error) {
		calls.Add(1)
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "ui-question", Name: "ask_user",
			Arguments: json.RawMessage(`{"title":"Fixture choice","prompt":"Keep this question pending while testing goal controls.","options":[{"id":"continue","label":"Continue","description":"Complete this fixture."},{"id":"stop","label":"Stop","description":"Stop this fixture."}],"multi_select":false,"required":true}`)}}}, nil
	}}
	config := core.Config{Control: goalFixtureAuthority(t), Directory: filepath.Join(directory, "core"), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	listener, release, err := server.Listen(config.Directory)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() {
		done <- (&server.Server{Engine: engine, Control: config.Control}).Serve(ctx, listener, func() error { close(ready); return nil })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("manual UI core did not stop")
		}
		if err := release(); err != nil {
			t.Error(err)
		}
	})
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	input := request(t)
	input.Prompt, input.Timeout = "hold-after-submit", 900
	spec := goalSpec(t, engine, input)
	spec.Limits.Deadline = time.Now().UTC().Add(15 * time.Minute)
	admitted, err := engine.CreateGoal(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	pin := spec.Template.Intent
	source := memory.Source{Workspace: input.Workspace, IntentID: pin.ID, Revision: pin.Revision, SHA256: pin.SHA256, Quote: "Check the fixture"}
	for _, note := range []struct {
		id, scope, state, content string
		expired                   bool
	}{
		{"ready-note", "workspace", "active", "The fixture uses a private Unix socket.", false},
		{"conflict-note", "workspace", "unresolved", "Two observations disagree about the fixture.", false},
		{"expired-note", "workspace", "active", "This earlier fixture observation has expired.", true},
		{"private-conflict", "user", "unresolved", "A private fixture observation remains unresolved.", false},
	} {
		workspace := input.Workspace
		if note.scope == "user" {
			workspace = ""
		}
		metadata := &memory.Metadata{Kind: "inferred", State: note.state, Reason: "Manual UI fixture with retained original evidence",
			Sources: []memory.Source{source}}
		if note.expired {
			past := time.Unix(1, 0).UTC()
			metadata.ExpiresAt = &past
		}
		change := memory.Change{Key: memory.Key{Scope: note.scope, Workspace: workspace, ID: note.id},
			RequestID: "seed-" + note.id, Content: note.content, Metadata: metadata}
		entry, err := engine.UpdateMemory(ctx, change)
		if err != nil {
			t.Fatal(err)
		}
		if note.id == "ready-note" {
			change.ExpectedRevision, change.RequestID = entry.Revision, "correct-ready"
			change.Content = "The fixture uses an isolated Biv Core Unix socket; this note retains its correction history."
			if _, err := engine.UpdateMemory(ctx, change); err != nil {
				t.Fatal(err)
			}
		}
	}
	changeGoal(t, engine, *admitted.Goal, "resume")
	goal := waitGoal(t, engine, admitted.GoalID, func(g core.Goal) bool {
		return g.Operation != nil && g.Operation.RunID != ""
	})
	for {
		run, events, changed, err := engine.Snapshot(goal.Operation.RunID, 0)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, event := range events {
			found = found || event.Kind == "question_requested"
		}
		if found {
			break
		}
		if run.State != core.Running {
			t.Fatalf("fixture ended before its pending question: %+v", events)
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("fixture never reached its pending question")
		}
	}
	stop, stopSignals := signal.NotifyContext(ctx, os.Interrupt)
	defer stopSignals()
	fmt.Printf("UI_READY pid=%d socket=%s workspace=%s goal=%s run=%s\n",
		os.Getpid(), server.Socket(config.Directory), input.Workspace, goal.ID, goal.Operation.RunID)
	<-stop.Done()
	if ctx.Err() != nil {
		t.Fatal("manual UI fixture timed out before completion")
	}
	final, err := engine.Goal(ctx, goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	events, _, err := engine.GoalEvents(ctx, goal.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	controls := map[string]int{}
	for _, event := range events {
		if event.Change != nil {
			controls[event.Change.Action]++
		}
	}
	if final.State != core.GoalStopped || calls.Load() != 1 || controls["pause"] != 1 ||
		controls["resume"] != 2 || controls["stop"] != 1 {
		t.Fatalf("manual controls or provider count differ: state=%s calls=%d controls=%v", final.State, calls.Load(), controls)
	}
	fmt.Printf("UI_VERIFIED goal=%s controls=%v provider_calls=%d\n", final.ID, controls, calls.Load())
}
