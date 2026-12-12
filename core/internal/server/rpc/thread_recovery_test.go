package rpc

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestOnlyAdmittedReservationsAndEffectsSurviveRestart(t *testing.T) {
	auth := newScreens(t)
	who, err := auth.server.store.Authenticate(auth.token)
	if err != nil {
		t.Fatal(err)
	}
	client, err := auth.server.store.SetupClient(who, "other-screen")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var live, lost p.ThreadResult
	var started p.TurnResult
	for _, boot := range []string{"first", "restarted"} {
		t.Run(boot, func(t *testing.T) {
			feed := new(core.CommitFeed)
			e, err := activefixture.New(t, t.Context(), core.Config{Directory: root, Commits: []*core.CommitFeed{feed}, Credentials: viewCredentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
				return provider.Turn{Text: "done"}, nil
			}}}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := e.Close(); err != nil {
					t.Error(err)
				}
			})
			s := New(auth.server.store, boot)
			ctx, stop := context.WithCancel(t.Context())
			v, err := RegisterView(ctx, s, e, feed, present.English, nil)
			if err != nil {
				stop()
				t.Fatal(err)
			}
			t.Cleanup(func() { stop(); <-v.Done() })
			if err = RegisterThreads(s, v, service.NewThreads(e, present.English)); err != nil {
				t.Fatal(err)
			}
			a := screenFixture{s, auth.token}.dial(t, nil)
			q := p.ThreadStartParams{RequestKey: "live", Workspace: ws}
			unused := p.ThreadStartParams{RequestKey: "lost", Workspace: ws}
			if boot == "first" {
				if _, err = e.Roster.SetDefault(ctx, &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
					t.Fatal(err)
				}
				live = invoke[p.ThreadResult](t, a, "thread/start", q)
				lost = invoke[p.ThreadResult](t, a, "thread/start", unused)
				started = invoke[p.TurnResult](t, a, "turn/start", p.TurnStartParams{Thread: live.Thread.ID, Text: "hello", RequestKey: "work"})
				waitTurn(t, e, started.Turn.ID)
				return
			}
			page := invoke[p.ThreadListResult](t, a, "thread/list", p.ThreadListParams{})
			if len(page.Threads) != 1 || page.Threads[0].ID != live.Thread.ID {
				t.Fatalf("unexpected surviving threads: %+v", page)
			}
			expectFault(t, a, "thread/read", p.ThreadReadParams{Thread: lost.Thread.ID}, p.CodeBiv, p.ErrNotFound)
			if retry := invoke[p.ThreadResult](t, a, "thread/start", q); retry != live {
				t.Fatalf("creation response was not recovered: %+v", retry)
			}
			if retry := invoke[p.TurnResult](t, a, "turn/start", p.TurnStartParams{Thread: live.Thread.ID, Text: "hello", RequestKey: "work"}); !reflect.DeepEqual(retry, started) || len(e.List()) != 1 {
				t.Fatalf("admission not recovered: %+v", retry)
			}
			b := screenFixture{s, client.Task.Token}.dial(t, nil)
			other := invoke[p.ThreadResult](t, b, "thread/start", q)
			if other.Thread.ID == live.Thread.ID {
				t.Fatal("another principal got a creation receipt")
			}
			next := invoke[p.TurnResult](t, b, "turn/start", p.TurnStartParams{Thread: live.Thread.ID, Text: "hello", RequestKey: "work"})
			if next.Turn.ID == started.Turn.ID || len(e.List()) != 2 {
				t.Fatal("another principal got an admission receipt")
			}
			waitTurn(t, e, next.Turn.ID)
			ex := invoke[p.ThreadExportResult](t, a, "thread/export", p.ThreadExportParams{Thread: live.Thread.ID})
			expectFault(t, b, "blob/read", p.BlobReadParams{Blob: ex.Blob}, p.CodeBiv, p.ErrNotFound)
		})
	}
}
