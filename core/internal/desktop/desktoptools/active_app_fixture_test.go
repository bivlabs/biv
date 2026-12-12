package desktoptools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/desktop/consent"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

func ExerciseActiveApp(t *testing.T, publish func(desktop.State) error, pause func(*desktop.Controller) error) (rejected bool, acts int) {
	t.Helper()
	dir, err := os.MkdirTemp("/private/tmp", "biv-a-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	ctx := limited(t)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	p := peerAt(t, desktop.Permissions{Accessibility: true, ScreenRecording: true}, dir)
	p.replies[desktop.ListMethod] = json.RawMessage(`{"apps":[{"bundle_id":"example.paper","name":"Paper"},{"bundle_id":"example.notes","name":"  Field\n\u202eNotes  "}]}`)
	db, err := sqlite.Open(ctx, filepath.Join(dir, "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := consent.OpenSQL(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	var ctl desktop.Controller
	p.l.BindController(&ctl)
	if err := ctl.Observe(dir, publish); err != nil {
		t.Fatal(err)
	}
	turn := ctl.Turn(p, dir, "guide")
	defer func() {
		if err := turn.End(ctx); err != nil {
			t.Error(err)
		}
	}()
	h := Handlers{Turn: turn, Consent: store,
		Question: func(context.Context, provider.ToolCall) (string, error) { return `{"choices":["allow"]}`, nil }}
	if _, err := h.authorize(ctx, "example.paper", false); err != nil {
		t.Fatal(err)
	}
	call := provider.ToolCall{Name: Act, Arguments: json.RawMessage(`{"app":"example.notes","action":"press","ref":"b1"}`)}
	assessed, _, err := h.Assess(ctx, call)
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan error, 1)
	p.mu.Lock()
	p.onResolve = func() { stopped <- pause(&ctl) }
	p.mu.Unlock()
	_, err = h.run(assessed, call)
	select {
	case stopErr := <-stopped:
		if stopErr != nil {
			t.Fatal(stopErr)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	return err != nil && turn.CheckAct() != nil, strings.Count(p.history(), desktop.ActMethod)
}
