package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/skills"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

func offerCaller(t *testing.T, ctx context.Context, s *Threads, grants ...string) control.Principal {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "control")
	storagecheck.OK(t, control.Initialize(dir))
	store, err := control.Open(dir)
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, store.Close()) })
	token, err := control.ReadOperatorToken(dir)
	storagecheck.OK(t, err)
	operator, err := store.Authenticate(token)
	storagecheck.OK(t, err)
	reg, err := store.Register(operator, control.Registration{RequestID: "screen", ClientName: "screen",
		Workspaces: []string{"/"}, Grants: append([]string{"submit", "read", "exec"}, grants...), ExpiresAt: time.Now().Add(time.Hour)})
	storagecheck.OK(t, err)
	who, err := store.Authenticate(reg.Token)
	storagecheck.OK(t, err)
	_, err = s.Engine.Roster.SetDefault(ctx, &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"})
	storagecheck.OK(t, err)
	return who
}

func admitOfferTurn(t *testing.T, ctx context.Context, s *Threads, ws string, grants ...string) []core.Event {
	t.Helper()
	who := offerCaller(t, ctx, s, grants...)
	thread, err := s.Start(ctx, who, p.ThreadStartParams{RequestKey: "reserve", Workspace: ws})
	storagecheck.OK(t, err)
	turn, err := s.StartTurn(ctx, who, p.TurnStartParams{Thread: thread.Thread.ID, RequestKey: "turn", Text: "inspect"})
	storagecheck.OK(t, err)
	return packRunEvents(t, ctx, s.Engine, core.RunID(turn.Turn.ID))
}

func TestOrdinaryTurnPackOffers(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	b := &codeOfferBackend{offer: make(chan []string, 1)}
	e, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: b,
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: b}})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, e.Close()) })
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	root, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	for _, id := range []string{"A", "B"} {
		packSkillFile(t, root, id, packBody)
	}
	_, err = e.Skills.AddPackRoot(ctx, root)
	storagecheck.OK(t, err)
	sha := fmt.Sprintf("%x", sha256.Sum256([]byte(packBody)))
	refs := []skills.Ref{{Scope: "pack", ID: "A", SHA256: sha}, {Scope: "pack", ID: "B", SHA256: sha}}
	for _, mode := range []string{"screen", "non-loop"} {
		t.Run(mode, func(t *testing.T) {
			s := NewThreads(e, present.English)
			if mode == "non-loop" {
				s.Policy = nil
			}
			events := admitOfferTurn(t, ctx, s, ws)
			req := events[0].Run.Request
			if names := b.firstOffer(t); slices.Contains(names, "skill_select") != (mode == "screen") {
				t.Fatalf("first offer: %v", names)
			}
			if mode == "screen" {
				if req.Loop.Version != 1 || req.AutoSkills == nil || !slices.Equal(req.AutoSkills.Candidates, refs) {
					t.Fatalf("screen admission: version %d, candidates %+v", req.Loop.Version, req.AutoSkills)
				}
			} else if req.Loop.Version != 0 || req.AutoSkills != nil {
				t.Fatalf("non-loop admission: version %d, candidates %+v", req.Loop.Version, req.AutoSkills)
			}
		})
	}
	t.Run("explicit-policy", func(t *testing.T) {
		req := core.Request{Workspace: ws, Loop: core.LoopRequest{Version: 1}, AutoSkills: &core.AutoSkillPolicy{
			Candidates: refs[1:], MaxCalls: 1, MaxBytes: 4096}}
		before, err := json.Marshal(req.AutoSkills)
		storagecheck.OK(t, err)
		applyLoopOffers(ctx, e, &req, nil)
		after, err := json.Marshal(req.AutoSkills)
		storagecheck.OK(t, err)
		if !bytes.Equal(before, after) {
			t.Fatalf("explicit policy: got %s, want %s", after, before)
		}
	})
}
