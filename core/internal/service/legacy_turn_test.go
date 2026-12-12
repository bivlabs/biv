package service_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

type turnFixture struct{ provider.Backend }

func (turnFixture) Complete(context.Context, provider.Input, func(string) error) (provider.Turn, error) {
	return provider.Turn{Text: "Done."}, nil
}

func (turnFixture) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture"}, nil
}

func TestLegacyForkContinuesWithoutFirstVisitEntry(t *testing.T) {
	f := newSignInFixture(t, provider.OpenAI, "", false)
	var entries []int
	f.s.Engine.SetOAuthBackend(provider.OpenAI, &recoveryBackend{call: func(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
		entries = append(entries, strings.Count(in.System, core.WorkspaceEntryHeader))
		return provider.Turn{Text: "done"}, nil
	}})
	source := f.admitted(t)
	fork, err := f.s.Fork(f.ctx, f.who, p.ThreadForkParams{Thread: f.q.Thread, AfterTurn: p.TurnID(source.ID), RequestKey: "fork"})
	storagecheck.OK(t, err)
	f.q.Thread, f.q.RequestKey = fork.Thread.ID, "continue"
	f.admitted(t)
	if !slices.Equal(entries, []int{1, 0}) {
		t.Fatalf("workspace entry counts on fresh and forked turns: %v", entries)
	}
}

func TestInteractiveProtocolTurnRequest(t *testing.T) {
	for _, tc := range []struct {
		grant, slotName   string
		write, exec, slot bool
	}{{"write", "", true, false, false}, {"exec", "default", false, true, true}, {"exec", "work", false, true, true}} {
		t.Run(tc.grant+tc.slotName, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			store, operator := legacyPrincipal(t)
			grants := []string{"submit", "read", tc.grant}
			if tc.exec {
				grants = append(grants, "memory.workspace.read")
			}
			issued, err := store.Register(operator, control.Registration{RequestID: "screen", ClientName: "screen",
				Workspaces: []string{"/"}, Grants: grants, ExpiresAt: time.Now().Add(time.Hour)})
			storagecheck.OK(t, err)
			client, err := store.Authenticate(issued.Token)
			storagecheck.OK(t, err)
			engine, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: turnFixture{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: turnFixture{}}})
			storagecheck.OK(t, err)
			t.Cleanup(func() { storagecheck.OK(t, engine.Close()) })
			route := modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture", Effort: "low"}
			if tc.slot {
				_, err = engine.Roster.SetSlots(ctx, []modelroster.Slot{{Name: tc.slotName, Primary: modelroster.Choice(route), SwitchAt: 20, StopAt: 3}})
			} else {
				_, err = engine.Roster.SetDefault(ctx, &route)
			}
			storagecheck.OK(t, err)
			ws, err := filepath.EvalSymlinks(t.TempDir())
			storagecheck.OK(t, err)
			s := service.NewThreads(engine, present.English)
			thread, err := s.Start(ctx, client, p.ThreadStartParams{Workspace: ws, RequestKey: "reserve"})
			storagecheck.OK(t, err)
			var picture bytes.Buffer
			storagecheck.OK(t, png.Encode(&picture, image.NewGray(image.Rect(0, 0, 1, 1))))
			ref, err := engine.Images.PutScoped(ctx, ws, "note.png", picture.Bytes())
			storagecheck.OK(t, err)
			for i, text := range []string{"Read the note.", "Continue."} {
				q := p.TurnStartParams{RequestKey: fmt.Sprintf("turn-%d", i), Thread: thread.Thread.ID, Text: text}
				identity, err := json.Marshal([3]string{issued.Client.ID, "turn/start", q.RequestKey})
				storagecheck.OK(t, err)
				want := core.Request{RequestID: fmt.Sprintf("%x", sha256.Sum256(identity)), ClientID: issued.Client.ID,
					Provider: provider.OpenAI, Auth: provider.OAuth, Model: "fixture", Reasoning: provider.Reasoning{Effort: "low"},
					Workspace: ws, Prompt: text, Mode: "work", AllowWrite: tc.write, AllowExec: tc.exec, ApprovalPolicy: "guarded"}
				modes := []string{"search", "fresh"}
				if tc.write {
					modes = append(modes, "local")
				}
				want.Browser = &browser.Policy{Caller: "turn", Priority: "interactive", Modes: modes, MaxReads: 12}
				want.Instructions, want.ObserveWorkspace, want.Research = turnpolicy.InteractiveInstructions, i == 0, true
				want.Loop, want.WorkDisposition = core.LoopRequest{Version: 1, Reads: 4}, core.WorkDispositionRequest{Version: 1}
				want.MaxRetries = 1
				want.MaxTasks, want.TaskTurns = 1, 256
				if i == 0 {
					if tc.slot {
						want.ModelSlot, want.AllowRouteChange, want.PlanSwitchOff = tc.slotName, true, true
						want.ModelChoice = &core.ModelChoice{Slot: tc.slotName, Candidate: "primary", Reason: "primary"}
					}
					q.Attachments = []p.BlobRef{p.BlobRef("blob:" + ref.ID)}
					ref.Name = ""
					want.Images = []images.Ref{ref}
				} else {
					route.Model, route.Effort = "different", "medium"
					_, err := engine.Roster.SetDefault(ctx, &route)
					storagecheck.OK(t, err)
					want.SessionID = core.SessionID(q.Thread)
				}
				if tc.exec {
					want.MemoryScope = "workspace"
				}
				if i == 1 {
					storagecheck.OK(t, engine.Quota.Record(quota.Status{Provider: "openai", Auth: "oauth", Source: "response", ObservedAt: time.Now().UTC(), Windows: []quota.Window{{Name: "weekly", UsedPercent: 99}}}))
					want.Research, want.Browser, want.Loop.Reads = false, nil, 0
				}
				result, err := s.StartTurn(ctx, client, q)
				storagecheck.OK(t, err)
				id := core.RunID(result.Turn.ID)
				_, admitted, err := engine.Event(id, 1)
				storagecheck.OK(t, err)
				if admitted.Run == nil || !reflect.DeepEqual(admitted.Run.Request, want) {
					t.Fatalf("admission %d:\ngot  %+v\nwant %+v", i, admitted.Run, want)
				}
				for {
					run, _, changed, err := engine.Snapshot(id, 0)
					storagecheck.OK(t, err)
					if run.State != core.Running {
						if run.State != core.Completed {
							t.Fatalf("turn %d: %s: %s", i, run.State, run.Error)
						}
						break
					}
					select {
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					case <-changed:
					}
				}
			}
		})
	}
}
