package rpc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/statefixture"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestLanguageSwitchPinsLiveTurnsAndReprojectsHistory(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	state := statefixture.Stores(t, dir)
	lang, err := service.OpenLanguage(ctx, state.Roster)
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	model := viewModel{complete: func(ctx context.Context, _ func(string) error) (provider.Turn, error) {
		select {
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		case <-release:
			return provider.Turn{Text: "done"}, nil
		}
	}}
	f := engineViewConfig(t, model, core.Config{Directory: dir, State: state, AdmitLanguage: lang.Admit})
	if _, err := f.engine.Roster.SetDefault(ctx, &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
		t.Fatal(err)
	}
	ops := service.NewThreads(f.engine, present.English)
	ops.Language = lang
	if err := RegisterThreads(f.server, f.view, ops); err != nil {
		t.Fatal(err)
	}
	peer, watch := f.dial(t, nil), f.dial(t, nil)
	watch.attach(t, p.AttachParams{})
	start := func(key string) p.Turn {
		th := invoke[p.ThreadResult](t, peer, "thread/start", p.ThreadStartParams{Workspace: f.workspace, RequestKey: key}).Thread
		return invoke[p.TurnResult](t, peer, "turn/start", p.TurnStartParams{RequestKey: key, Thread: th.ID, Text: "hello"}).Turn
	}
	first := start("one")
	if err := lang.Set(ctx, "ko"); err != nil {
		t.Fatal(err)
	}
	if got, err := lang.Current(ctx); err != nil || got != "" {
		t.Fatalf("uncommitted boundary changed existing screen language: %q, %v", got, err)
	}
	second := start("two")
	if first.Display.Title != "Your request" || second.Display.Title != "요청하신 일" {
		t.Fatalf("turn acknowledgments: %q / %q", first.Display.Title, second.Display.Title)
	}
	readFirst := func() p.ThreadReadResult {
		return invoke[p.ThreadReadResult](t, peer, "thread/read", p.ThreadReadParams{Thread: first.Thread})
	}
	if h := readFirst(); len(h.Turns) != 1 || h.Turns[0].Display.Title != first.Display.Title {
		t.Fatalf("thread/read changed a running turn's language: %+v", h.Turns)
	}
	close(release)
	done := map[p.TurnID]string{}
	for len(done) < 2 {
		m := watch.recv(t)
		if m.Method == "turn/completed" {
			var c p.TurnChanged
			if err := json.Unmarshal(m.Params, &c); err != nil {
				t.Fatal(err)
			}
			done[c.Turn.ID] = c.Turn.Display.Title
		}
	}
	if done[first.ID] != "Request finished" || done[second.ID] != "작업 완료" {
		t.Fatalf("live language changed mid-turn: %v", done)
	}
	h := readFirst()
	if len(h.Turns) != 1 || h.Turns[0].Display.Title != "작업 완료" {
		t.Fatalf("old thread not re-projected: %+v", h.Turns)
	}
}
