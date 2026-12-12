package service_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/service/testdata/indexfixture"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

type stateModel struct {
	turnFixture
	scenario string
	entered  chan struct{}
}

func (m stateModel) Complete(ctx context.Context, _ provider.Input, _ func(string) error) (provider.Turn, error) {
	switch m.scenario {
	case "running", "stopped":
		close(m.entered)
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	case "failed":
		return provider.Turn{}, errors.New("fixture failure")
	case "approval":
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "file", Name: "write_file", Arguments: []byte(`{"path":"note","content":"test"}`)}}}, nil
	case "question":
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "choose", Name: "ask_user", Arguments: []byte(`{"title":"Format","prompt":"Which format?","options":[],"multi_select":false,"required":true}`)}}}, nil
	default:
		return provider.Turn{Text: "Done."}, nil
	}
}

func TestThreadLastState(t *testing.T) {
	for _, tc := range []struct {
		name string
		want p.TurnState
	}{
		{"empty", ""}, {"running", p.TurnRunning}, {"approval", p.TurnWaiting}, {"question", p.TurnWaiting},
		{"completed", p.TurnCompleted}, {"stopped", p.TurnStopped}, {"failed", p.TurnFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			_, who := legacyPrincipal(t)
			model := stateModel{scenario: tc.name, entered: make(chan struct{})}
			e, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: turnFixture{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: model}})
			storagecheck.OK(t, err)
			t.Cleanup(func() { storagecheck.OK(t, e.Close()) })
			s := service.NewThreads(e, present.English)
			ws, err := filepath.EvalSymlinks(t.TempDir())
			storagecheck.OK(t, err)
			var id p.ThreadID
			if tc.name == "empty" {
				r, err := s.Start(ctx, who, p.ThreadStartParams{Workspace: ws, RequestKey: "reserve"})
				storagecheck.OK(t, err)
				id = r.Thread.ID
			} else {
				req, err := core.ParseRequest(core.Request{RequestID: "turn", Provider: provider.OpenAI, Auth: provider.APIKey,
					Model: "fixture", Prompt: "Prepare a note.", Mode: "work", Workspace: ws, AllowWrite: true, ApprovalPolicy: "ask"})
				storagecheck.OK(t, err)
				r, err := e.Submit(ctx, req)
				storagecheck.OK(t, err)
				id = p.ThreadID(r.SessionID)
				if tc.name == "running" || tc.name == "stopped" {
					select {
					case <-model.entered:
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
					if tc.name == "stopped" {
						storagecheck.OK(t, e.Cancel(r.ID))
					}
				}
				if tc.name != "running" {
					awaitStateFixture(t, ctx, e, r.ID, tc.name)
				}
			}
			for _, caught := range []bool{false, true} {
				index := indexfixture.New(t, e, caught)
				s.Index = index
				list, err := s.List(ctx, who, p.ThreadListParams{Workspace: ws})
				storagecheck.OK(t, err)
				index.Verify(t)
				if len(list.Threads) != 1 || list.Threads[0].LastState != tc.want {
					t.Fatalf("caught=%t list: %+v, want %q", caught, list, tc.want)
				}
			}
			cut, err := s.Cut(ctx, who, id)
			storagecheck.OK(t, err)
			got, err := s.Read(ctx, who, p.ThreadReadParams{Thread: id}, cut)
			storagecheck.OK(t, err)
			if got.Thread.LastState != tc.want {
				t.Fatalf("read: %+v, want %q", got.Thread, tc.want)
			}
			if tc.name == "empty" {
				raw, err := json.Marshal(got.Thread)
				storagecheck.OK(t, err)
				if bytes.Contains(raw, []byte(`"last_state"`)) {
					t.Fatalf("unexpected last_state: %s", raw)
				}
			}
		})
	}
}

func awaitStateFixture(t *testing.T, ctx context.Context, e *core.Engine, id core.RunID, scenario string) {
	t.Helper()
	for {
		r, events, changed, err := e.Snapshot(id, 0)
		storagecheck.OK(t, err)
		for _, event := range events {
			if scenario == "question" && event.Kind == "question_requested" || scenario == "approval" && event.Kind == "approval_requested" {
				return
			}
		}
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
