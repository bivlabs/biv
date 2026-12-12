package rpc

import (
	"maps"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/titlefixture"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestTitleViewBootstrapFollowsFirstRequest(t *testing.T) {
	e, err := activefixture.New(t, t.Context(), core.Config{Directory: titlefixture.Write(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	titlefixture.Label(t, e)
	titlefixture.Erase(t, e)
	v := newView("titles", nil)
	c := consumer{v: v, source: e, lang: present.English, cursor: map[core.RunID]uint64{}, active: map[core.RunID]*present.Run{}}
	if err := c.bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	titles := map[string]string{}
	for id, thread := range v.index.threads {
		titles[string(id)] = thread.Title
	}
	erased := titles["erased"]
	delete(titles, "erased")
	want := map[string]string{"loop": "Plan the garden beds", "labelled": "Kept label", "cleared": "Clear the label", "plain": ""}
	if !maps.Equal(titles, want) || strings.Contains(erased, titlefixture.Erased) ||
		utf8.RuneCountInString(erased) != utf8.RuneCountInString("remembered garden plan") {
		t.Fatalf("live titles %v and %q", titles, erased)
	}
}

func TestTitleViewLiveFirstEventLabelsAndRewrite(t *testing.T) {
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	first := func(prompt string) core.Event {
		run := core.Run{ID: "root", SessionID: "thread", SessionIndex: 1, State: core.Running, CreatedAt: at, UpdatedAt: at,
			Request: core.Request{Workspace: "/ws", Prompt: prompt, Loop: core.LoopRequest{Version: 1}}}
		return core.Event{RunID: run.ID, Sequence: 1, Kind: "state", Time: at, Run: &run}
	}
	label := func(text string, minute int) core.Event {
		return core.Event{RunID: "root", Kind: "session_label_changed", Time: at.Add(time.Duration(minute) * time.Minute),
			SessionLabel: &core.SessionLabelChange{Workspace: "/ws", SessionID: "thread", Label: text}}
	}
	v := newView("titles", nil)
	title := func(e core.Event) string {
		t.Helper()
		v.mu.Lock()
		defer v.mu.Unlock()
		if err := v.applyLocked(e, nil, false); err != nil {
			t.Fatal(err)
		}
		return v.index.threads[p.ThreadID("thread")].Title
	}
	steps := []struct {
		event core.Event
		want  string
	}{
		{first("Water the plants\nevery day"), "Water the plants"},
		{label("Named", 1), "Named"},
		{label("", 2), "Water the plants"},
	}
	for i, step := range steps {
		if got := title(step.event); got != step.want {
			t.Fatalf("step %d: title %q, want %q", i, got, step.want)
		}
	}
	v.index.invalidate("root")
	if got := title(first("**********")); got != "" {
		t.Fatalf("rewritten first request kept title %q", got)
	}
	if got := title(label("", 3)); got != "" {
		t.Fatalf("cleared label after rewrite brought back %q", got)
	}
}
