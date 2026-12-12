package extbind

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/ext/mcpclient"
	"github.com/bivlabs/biv/core/internal/ext/trust"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/stateboot"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type model struct {
	provider.Backend
	calls []provider.ToolCall
}

func (m model) Complete(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	if in.Messages[len(in.Messages)-1].Role == provider.User && len(m.calls) > 0 {
		return provider.Turn{ToolCalls: m.calls}, nil
	}
	return provider.Turn{Text: "done"}, nil
}
func (model) Compact(context.Context, provider.Input) (provider.Compacted, error) {
	return provider.Compacted{Messages: []provider.Message{{Role: provider.Assistant, Content: "summary"}}}, nil
}

type credential struct{}

func (credential) Get(context.Context, provider.Name, provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: provider.APIKey, AccessToken: "fixture"}, nil
}

type fixture struct {
	t         *testing.T
	ctx       context.Context
	engine    *core.Engine
	config    core.Config
	server    *mcp.Server
	workspace string
	down      atomic.Bool
	dials     atomic.Int32
	n         atomic.Int32
}

func newFixture(t *testing.T, calls ...provider.ToolCall) *fixture {
	return configuredFixture(t, nil, calls...)
}

func configuredFixture(t *testing.T, configure func(*fixture, *Binder), calls ...provider.ToolCall) *fixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	dir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	db := storagecheck.ProfileDB(t, dir)
	srv := Server{Config: mcpclient.Config{Name: "notes", Origin: "user"}, ID: "user/notes", Fingerprint: trust.Fingerprint(strings.Repeat("a", 64))}
	b, err := Open(ctx, db, Options{Resolve: func(context.Context, string) ([]Server, error) { return []Server{srv}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.trust.Decide(ctx, trust.Subject{Kind: trust.KindMCPServer, Origin: trust.OriginUser, ID: srv.ID}, "", srv.Fingerprint, trust.Allowed); err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, ctx: ctx, workspace: t.TempDir(), server: mcp.NewServer(&mcp.Implementation{Name: "notes", Version: "1"}, nil)}
	f.workspace, err = filepath.EvalSymlinks(f.workspace)
	if err != nil {
		t.Fatal(err)
	}
	b.connect = func(ctx context.Context, cfg mcpclient.Config, ports mcpclient.Ports) (*mcpclient.Session, error) {
		f.dials.Add(1)
		if f.down.Load() {
			return nil, errors.New("fixture server down")
		}
		a, z := mcp.NewInMemoryTransports()
		ss, err := f.server.Connect(ctx, a, nil)
		if err != nil {
			return nil, err
		}
		return mcpclient.ConnectLocal(ctx, cfg, ports, z, ss.Close)
	}
	state, err := stateboot.EngineStores(ctx, db, filepath.Join(dir, "skills"))
	if err != nil {
		t.Fatal(err)
	}
	f.config = core.Config{Directory: dir, State: state, ExtTools: b, Credentials: credential{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: model{calls: calls}}}
	if configure != nil {
		configure(f, b)
	}
	f.engine, err = core.New(ctx, f.config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.engine.Close(); err != nil {
			t.Error(err)
		}
	})
	return f
}
func (f *fixture) add(name string, a *mcp.ToolAnnotations, fn mcp.ToolHandler) {
	if fn == nil {
		fn = func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return text("called:" + name), nil
		}
	}
	f.server.AddTool(&mcp.Tool{Name: name, Description: name + " a note", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false}`), Annotations: a}, fn)
}
func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}
func (f *fixture) submit(q core.Request) core.Run {
	f.t.Helper()
	q.RequestID = fmt.Sprintf("request-%d", f.n.Add(1))
	q.Model, q.Provider, q.Auth, q.Timeout = "fixture", provider.OpenAI, provider.APIKey, 20
	if q.MaxTurns == 0 {
		q.MaxTurns = 3
	}
	q.Workspace, q.Mode, q.Prompt, q.MaxTokens = f.workspace, "work", "Answer the question", 100
	r, err := f.engine.Submit(f.ctx, q)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}
func (f *fixture) wait(id core.RunID, kind string) []core.Event {
	f.t.Helper()
	return f.waitAfter(id, kind, 0)
}
func (f *fixture) waitAfter(id core.RunID, kind string, cursor uint64) []core.Event {
	f.t.Helper()
	var all []core.Event
	for {
		r, events, changed, err := f.engine.Snapshot(id, cursor)
		if err != nil {
			f.t.Fatal(err)
		}
		all = append(all, events...)
		for _, ev := range events {
			cursor = ev.Sequence
			if ev.Kind == kind {
				return []core.Event{ev}
			}
		}
		if r.State != core.Running && cursor >= r.Sequence {
			if r.State != core.Completed || kind != "" {
				f.t.Fatalf("waiting for %q: %s %s", kind, r.State, r.Error)
			}
			return all
		}
		if cursor < r.Sequence {
			continue
		}
		select {
		case <-changed:
		case <-f.ctx.Done():
			f.t.Fatal(f.ctx.Err())
		}
	}
}
func brief(kind string) provider.ToolCall {
	scale := ""
	if kind != "answer" {
		scale = `,"scale":"small_change"`
	}
	return provider.ToolCall{ID: "brief", Name: "set_brief", Arguments: json.RawMessage(fmt.Sprintf(`{"kind":%q%s,"goal":"check notes","for_whom":"owner","done_when":["checked"],"files_estimate":0}`, kind, scale))}
}
func outside(name string) provider.ToolCall {
	return provider.ToolCall{ID: "call-" + name, Name: "mcp__notes__" + name, Arguments: json.RawMessage(`{}`)}
}
func loop() core.Request { return core.Request{Loop: core.LoopRequest{Version: 1}} }
func result(t *testing.T, events []core.Event, id string) provider.Message {
	t.Helper()
	for _, ev := range events {
		if m := ev.Message; m != nil && m.ToolCallID == id {
			return *m
		}
	}
	t.Fatalf("no result for %s", id)
	return provider.Message{}
}
