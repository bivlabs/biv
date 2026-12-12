package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service/testdata/indexfixture"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

var runNamesCaptured = regexp.MustCompile(`captured_at\\":\\"[^\\]*\\"`)

type runNamesBackend struct {
	provider.Backend
	mu     sync.Mutex
	inputs [][]byte
}

func (*runNamesBackend) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture"}, nil
}

func (b *runNamesBackend) Complete(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	in.RunID, in.CacheKey = "", ""
	data, err := json.Marshal(in)
	if err != nil {
		return provider.Turn{}, err
	}
	data = runNamesCaptured.ReplaceAll(data, []byte("captured_at"))
	b.mu.Lock()
	b.inputs = append(b.inputs, data)
	b.mu.Unlock()
	return provider.Turn{Text: "done"}, nil
}

func (b *runNamesBackend) taken() [][]byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.inputs)
}

func runNamesSettled(t *testing.T, ctx context.Context, e *core.Engine, id core.RunID) {
	t.Helper()
	for {
		r, _, changed, err := e.Snapshot(id, 0)
		storagecheck.OK(t, err)
		if r.State != core.Running {
			return
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestStartTurnRunNames(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	b := &runNamesBackend{}
	e, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: b,
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: b}})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, e.Close()) })
	ws, err := filepath.EvalSymlinks(t.TempDir())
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
	settled := func(th p.ThreadID, key string, o *p.TurnOptions) p.TurnResult {
		t.Helper()
		r, err := turn(th, key, o)
		storagecheck.OK(t, err)
		runNamesSettled(t, ctx, e, core.RunID(r.Turn.ID))
		return r
	}
	list := func(q p.ThreadListParams) []p.Thread {
		t.Helper()
		q.Workspace = ws
		out, err := s.List(ctx, who, q)
		storagecheck.OK(t, err)
		return out.Threads
	}
	ids := func(threads []p.Thread) []p.ThreadID {
		out := make([]p.ThreadID, 0, len(threads))
		for _, th := range threads {
			out = append(out, th.ID)
		}
		slices.Sort(out)
		return out
	}
	sorted := func(in ...p.ThreadID) []p.ThreadID { return slices.Sorted(slices.Values(in)) }

	nightly, plain, weekly := thread("nightly"), thread("plain"), thread("weekly")
	first := settled(nightly, "nightly", &p.TurnOptions{Name: "nightly-build", Origin: "cron"})
	settled(plain, "plain", nil)
	settled(weekly, "weekly", &p.TurnOptions{Name: "weekly report", Origin: "cron"})

	t.Run("provider", func(t *testing.T) {
		inputs := b.taken()
		if len(inputs) != 3 {
			t.Fatalf("model calls: %d, want 3", len(inputs))
		}
		if !bytes.Equal(inputs[0], inputs[1]) {
			at := 0
			for at < min(len(inputs[0]), len(inputs[1])) && inputs[0][at] == inputs[1][at] {
				at++
			}
			from := max(at-80, 0)
			t.Fatalf("a named run reached the model differently at byte %d:\n%.240s\n%.240s", at, inputs[0][from:], inputs[1][from:])
		}
		for _, input := range inputs {
			for _, words := range []string{"nightly-build", "weekly report", "cron"} {
				if bytes.Contains(input, []byte(words)) {
					t.Fatalf("the model saw %q", words)
				}
			}
		}
	})
	t.Run("list", func(t *testing.T) {
		byID := map[p.ThreadID]p.Thread{}
		for _, th := range list(p.ThreadListParams{}) {
			byID[th.ID] = th
		}
		if got := byID[nightly]; got.Name != "nightly-build" || got.Origin != "cron" || got.Title != "nightly-build" {
			t.Fatalf("named thread: %+v", got)
		}
		if got := byID[plain]; got.Name != "" || got.Origin != "" || got.Title == "nightly-build" || len(byID) != 3 {
			t.Fatalf("plain thread: %+v of %d", got, len(byID))
		}
		raw, err := json.Marshal(byID[plain])
		storagecheck.OK(t, err)
		if bytes.Contains(raw, []byte(`"name"`)) || bytes.Contains(raw, []byte(`"origin"`)) {
			t.Fatalf("plain thread carries names: %s", raw)
		}
		for _, tc := range []struct {
			q    p.ThreadListParams
			want []p.ThreadID
		}{
			{p.ThreadListParams{Name: "nightly-build"}, sorted(nightly)},
			{p.ThreadListParams{Origin: "cron"}, sorted(nightly, weekly)},
			{p.ThreadListParams{Name: "weekly report", Origin: "cron"}, sorted(weekly)},
			{p.ThreadListParams{Name: "nightly-build", Origin: "manual"}, sorted()},
			{p.ThreadListParams{Name: "nightly"}, sorted()},
		} {
			if got := ids(list(tc.q)); !slices.Equal(got, tc.want) {
				t.Fatalf("%+v: got %v, want %v", tc.q, got, tc.want)
			}
		}
	})
	t.Run("index", func(t *testing.T) {
		defer func() { s.Index = nil }()
		for _, caught := range []bool{false, true} {
			index := indexfixture.New(t, e, caught)
			s.Index = index
			got := list(p.ThreadListParams{Origin: "cron"})
			index.Verify(t)
			if !slices.Equal(ids(got), sorted(nightly, weekly)) {
				t.Fatalf("caught=%t: %+v", caught, got)
			}
			for _, th := range got {
				if th.Origin != "cron" || th.Name == "" || th.Title != th.Name {
					t.Fatalf("caught=%t: %+v", caught, th)
				}
			}
		}
	})
	t.Run("pages", func(t *testing.T) {
		page, err := s.List(ctx, who, p.ThreadListParams{Workspace: ws, Origin: "cron", Limit: 1})
		storagecheck.OK(t, err)
		if len(page.Threads) != 1 || page.Next == "" {
			t.Fatalf("first page: %+v", page)
		}
		rest, err := s.List(ctx, who, p.ThreadListParams{Workspace: ws, Origin: "cron", Limit: 1, Cursor: page.Next})
		storagecheck.OK(t, err)
		if len(rest.Threads) != 1 || rest.Next != "" ||
			!slices.Equal(ids(slices.Concat(page.Threads, rest.Threads)), sorted(nightly, weekly)) {
			t.Fatalf("second page: %+v", rest)
		}
		for _, q := range []p.ThreadListParams{{Workspace: ws, Cursor: page.Next}, {Workspace: ws, Name: "nightly-build", Cursor: page.Next}} {
			if _, err := s.List(ctx, who, q); !errors.Is(err, core.ErrInvalid) {
				t.Fatalf("%+v: got %v, want the cursor refused", q, err)
			}
		}
	})
	t.Run("replay", func(t *testing.T) {
		if again := thread("nightly"); again != nightly {
			t.Fatalf("thread replay: %s, want %s", again, nightly)
		}
		same, err := turn(nightly, "nightly", &p.TurnOptions{Name: "nightly-build", Origin: "cron"})
		storagecheck.OK(t, err)
		if same.Turn.ID != first.Turn.ID {
			t.Fatalf("replay started %s, want %s", same.Turn.ID, first.Turn.ID)
		}
		for _, o := range []*p.TurnOptions{{Name: "renamed", Origin: "cron"}, {Name: "nightly-build"}, nil} {
			if _, err := turn(nightly, "nightly", o); !errors.Is(err, core.ErrConflict) {
				t.Fatalf("replay with %+v: got %v, want a conflict", o, err)
			}
		}
		if got := list(p.ThreadListParams{Name: "nightly-build"}); len(got) != 1 || got[0].ID != nightly {
			t.Fatalf("after replays: %+v", got)
		}
	})
	t.Run("first turn only", func(t *testing.T) {
		if _, err := turn(nightly, "later", &p.TurnOptions{Origin: "cron"}); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("named later turn: got %v, want an invalid request", err)
		}
	})
	t.Run("invalid", func(t *testing.T) {
		for i, words := range []string{" lead", "trail ", "two\nlines", "tab\tinside", strings.Repeat("x", 121), "bad\xff"} {
			th := thread("invalid-" + string(rune('a'+i)))
			for _, o := range []*p.TurnOptions{{Name: words}, {Origin: words}} {
				if _, err := turn(th, "invalid", o); !errors.Is(err, core.ErrInvalid) {
					t.Fatalf("%q: got %v, want an invalid request", words, err)
				}
			}
			if _, err := s.List(ctx, who, p.ThreadListParams{Workspace: ws, Name: words}); !errors.Is(err, core.ErrInvalid) {
				t.Fatalf("filter %q: got %v, want an invalid request", words, err)
			}
		}
		if _, err := turn(thread("longest"), "longest", &p.TurnOptions{Name: strings.Repeat("이", 120)}); err != nil {
			t.Fatalf("120 characters: %v", err)
		}
	})
}
