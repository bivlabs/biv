package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

type doneBackend struct{ provider.Backend }

func (doneBackend) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture"}, nil
}

func (doneBackend) Complete(context.Context, provider.Input, func(string) error) (provider.Turn, error) {
	return provider.Turn{Text: "done"}, nil
}

func TestStartTurnSkillsOff(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	b := doneBackend{}
	e, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: b,
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: b}})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, e.Close()) })
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	root, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	for _, id := range []string{"A", "B", "C"} {
		packSkillFile(t, root, id, packBody)
	}
	_, err = e.Skills.AddPackRoot(ctx, root)
	storagecheck.OK(t, err)
	s := NewThreads(e, present.English)
	who := offerCaller(t, ctx, s)
	thread := func(key string) p.ThreadID {
		r, err := s.Start(ctx, who, p.ThreadStartParams{RequestKey: "reserve-" + key, Workspace: ws})
		storagecheck.OK(t, err)
		return r.Thread.ID
	}
	turn := func(th p.ThreadID, key string, o *p.TurnOptions) (p.TurnResult, error) {
		return s.StartTurn(ctx, who, p.TurnStartParams{Thread: th, RequestKey: key, Text: "inspect", Options: o})
	}
	offered := func(r p.TurnResult) []string {
		events := packRunEvents(t, ctx, e, core.RunID(r.Turn.ID))
		var ids []string
		if auto := events[0].Run.Request.AutoSkills; auto != nil {
			for _, ref := range auto.Candidates {
				ids = append(ids, ref.ID)
			}
		}
		return ids
	}
	many := func(n int) []string {
		keys := make([]string, n)
		for i := range keys {
			keys[i] = fmt.Sprintf("pack/s%02d", i)
		}
		return keys
	}
	for _, tc := range []struct {
		name string
		o    *p.TurnOptions
		want []string
	}{
		{"no-options", nil, []string{"A", "B", "C"}},
		{"empty-options", &p.TurnOptions{}, []string{"A", "B", "C"}},
		{"one-off", &p.TurnOptions{SkillsOff: []string{"pack/B"}}, []string{"A", "C"}},
		{"sixty-four", &p.TurnOptions{SkillsOff: many(64)}, []string{"A", "B", "C"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := turn(thread(tc.name), tc.name, tc.o)
			storagecheck.OK(t, err)
			if got := offered(r); !slices.Equal(got, tc.want) {
				t.Fatalf("candidates: got %v, want %v", got, tc.want)
			}
		})
	}
	t.Run("invalid", func(t *testing.T) {
		for i, off := range [][]string{{"B"}, {"workspace/B"}, {"pack/"}, {"pack/../B"}, {"pack/B", "user/A"}, many(65)} {
			key := fmt.Sprintf("invalid-%d", i)
			if _, err := turn(thread(key), key, &p.TurnOptions{SkillsOff: off}); !errors.Is(err, core.ErrInvalid) {
				t.Fatalf("%v: got %v, want an invalid request", off, err)
			}
		}
	})
	t.Run("replay", func(t *testing.T) {
		th := thread("replay")
		off := &p.TurnOptions{SkillsOff: []string{"pack/A"}}
		first, err := turn(th, "replay", off)
		storagecheck.OK(t, err)
		if got := offered(first); !slices.Equal(got, []string{"B", "C"}) {
			t.Fatalf("candidates: %v", got)
		}
		again, err := turn(th, "replay", &p.TurnOptions{SkillsOff: []string{"pack/A"}})
		storagecheck.OK(t, err)
		if again.Turn.ID != first.Turn.ID {
			t.Fatalf("replay started %s, want %s", again.Turn.ID, first.Turn.ID)
		}
		for _, o := range []*p.TurnOptions{{SkillsOff: []string{"pack/B"}}, nil} {
			if _, err := turn(th, "replay", o); !errors.Is(err, core.ErrConflict) {
				t.Fatalf("replay with %+v: got %v, want a conflict", o, err)
			}
		}
	})
}
