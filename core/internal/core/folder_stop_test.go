package core_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

type dispatchSignIn struct {
	credentials
	once sync.Once
	hold func()
}

func (s *dispatchSignIn) Availability(provider.Name, provider.AuthMode) string {
	s.once.Do(s.hold)
	return ""
}

func TestFolderStopFencesPreviouslySelectedQueueDispatch(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	selected, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	var expired bool
	creds := &dispatchSignIn{hold: func() {
		close(selected)
		select {
		case <-release:
		case <-ctx.Done():
			expired = true
		}
	}}
	adapter := backend{func(context.Context, provider.Input) (provider.Turn, error) { return provider.Turn{Text: "ok"}, nil }}
	e, err := newTestEngine(t, ctx, core.Config{Directory: t.TempDir(), Credentials: creds, Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	slot := modelroster.Slot{Name: "later", Primary: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "fixture"}, SwitchAt: 20, StopAt: 3}
	if _, err := e.Roster.SetSlots(ctx, []modelroster.Slot{slot}); err != nil {
		t.Fatal(err)
	}
	req := request(t)
	req.ClientID, req.Auth = "screen", provider.OAuth
	head, err := e.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, e, head.ID)
	next := req
	next.RequestID, next.ModelSlot, next.SessionID = "later", slot.Name, head.SessionID
	next.Provider, next.Model, next.Auth = "", "", ""
	key := core.QueueKey{Workspace: req.Workspace, SessionID: head.SessionID}
	mutateQueue(t, e, key, core.QueueChange{RequestID: "add", Action: "add", Request: &next})
	select {
	case <-selected:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	result, err := core.StopFolder(ctx, e, core.Quit{ClientID: req.ClientID, Workspace: req.Workspace, RequestID: "stop"},
		func(f func() error) error { return f() }, func(core.Run) bool { return true },
		func(map[core.RunID]bool, []string, *p.FolderStopResult) error { return nil })
	if err != nil || !slices.Equal(result.PausedItems, []string{next.RequestID}) {
		t.Fatal(result, err)
	}
	unblock()
	v := waitQueue(t, e, key, func(v core.QueueView) bool {
		return queueItemState(v, next.RequestID) != "submitting"
	})
	if expired || !v.Policy.Paused || queueItemState(v, next.RequestID) != "waiting" || len(e.List()) != 1 {
		t.Fatalf("frozen dispatch escaped the cut: runs=%d item=%s paused=%v", len(e.List()), queueItemState(v, next.RequestID), v.Policy.Paused)
	}
	mutateQueue(t, e, key, core.QueueChange{Action: "resume", RequestID: "resume"})
	waitQueue(t, e, key, func(v core.QueueView) bool { return queueItemState(v, next.RequestID) == "completed" })
}
