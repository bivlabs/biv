package rpc_test

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/server/rpc"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/statefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

type guideBackend struct {
	provider.Backend
	listed bool
}

func (b *guideBackend) Complete(_ context.Context, _ provider.Input, emit func(string) error) (provider.Turn, error) {
	if !b.listed {
		b.listed = true
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "list", Name: "run_command",
			Arguments: []byte(`{"argv":["ls","README.md"],"timeout_seconds":10}`)}}}, nil
	}
	for _, text := range []string{"시작 안내는 ", "README.md에 있어요."} {
		if err := emit(text); err != nil {
			return provider.Turn{}, err
		}
	}
	return provider.Turn{Text: "시작 안내는 README.md에 있어요."}, nil
}

type flowCredentials struct{}

func (flowCredentials) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture"}, nil
}

func recordingDir(t *testing.T) string {
	t.Helper()
	dir := shortFixtureDir(t, "biv-flow-")
	if err := control.Initialize(filepath.Join(dir, "control")); err != nil {
		t.Fatal(err)
	}
	return dir
}

type flowServer struct {
	fixture
	engine *core.Engine
	view   *rpc.View
}

type flowSettings struct {
	accounts    *service.Accounts
	interactive bool
	settings    bool
	upload      bool
	clock       func() time.Time
	listener    func(net.Listener) net.Listener
	lang        present.Lang
	ops         func(*service.Threads)
}

func serveRecording(t *testing.T, backend provider.Backend) flowServer {
	t.Helper()
	return bootRecording(t, recordingDir(t), backend, flowCredentials{})
}

func bootRecording(t *testing.T, dir string, backend provider.Backend, credentials core.Credentials, settings ...flowSettings) flowServer {
	t.Helper()
	cfg := flowSettings{lang: present.Korean}
	if len(settings) > 0 {
		cfg = settings[0]
	}
	engineCfg := fixtureConfig(t, core.Config{Directory: dir, Credentials: credentials, Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend}})
	var language *service.Language
	if cfg.settings {
		if engineCfg.State == nil {
			engineCfg.State = statefixture.Stores(t, dir)
		}
		var err error
		language, err = service.OpenLanguage(t.Context(), engineCfg.State.Roster)
		if err != nil {
			t.Fatal(err)
		}
		engineCfg.AdmitLanguage, engineCfg.SetLanguage = language.Admit, language.Set
	}
	httpListener, rpcListener, release, err := server.ListenPair(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := release(); err != nil {
			t.Error(err)
		}
	})
	path := filepath.Join(dir, "control")
	store, err := control.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	token, err := control.ReadOperatorToken(path)
	if err != nil {
		t.Fatal(err)
	}
	operator, err := store.Authenticate(token)
	if err != nil {
		t.Fatal(err)
	}
	client, err := store.SetupClient(operator, "screen")
	if err != nil {
		t.Fatal(err)
	}
	timeout := 20 * time.Second
	if os.Getenv("BIV_PROTOCOL_BENCH") == "1" {
		timeout = 4 * time.Minute
	}
	ctx, stop := context.WithTimeout(t.Context(), timeout)
	t.Cleanup(stop)
	feed := new(core.CommitFeed)
	engineCfg.Control, engineCfg.Commits = store, []*core.CommitFeed{feed}
	engine, err := activefixture.New(t, ctx, engineCfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := engine.Roster.SetDefault(ctx, &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
		t.Fatal(err)
	}
	s := rpc.New(store, rand.Text())
	v, err := rpc.RegisterView(ctx, s, engine, feed, cfg.lang, cfg.clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop(); <-v.Done() })
	threads := service.NewThreads(engine, cfg.lang)
	threads.Language = language
	if !cfg.interactive {
		threads.Policy = nil
	}
	if a, ok := credentials.(interface {
		Availability(provider.Name, provider.AuthMode) string
	}); ok {
		threads.Availability = a.Availability
	}
	if cfg.ops != nil {
		cfg.ops(threads)
	}
	if err := rpc.RegisterThreads(s, v, threads); err != nil {
		t.Fatal(err)
	}
	if err := rpc.RegisterProcessCleanup(s, service.ProcessCleanup{Checks: threads.Checks}); err != nil {
		t.Fatal(err)
	}
	if err := rpc.RegisterProcessFit(s, service.ProcessFit{Threads: threads}); err != nil {
		t.Fatal(err)
	}
	if cfg.accounts != nil {
		if err := rpc.RegisterAccounts(s, v, cfg.accounts); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(cfg.accounts.Close)
	}
	if cfg.upload {
		ops, err := service.NewUploads(ctx, threads, storagecheck.ProfileDB(t, t.TempDir()))
		if err != nil {
			t.Fatal(err)
		}
		if err := rpc.RegisterUpload(s, ops); err != nil {
			t.Fatal(err)
		}
	}
	httpServer := &server.Server{Engine: engine, Control: store, Stop: stop}
	ready, done := make(chan struct{}), make(chan error, 2)
	if cfg.listener != nil {
		rpcListener = cfg.listener(rpcListener)
	}
	go func() { done <- s.Serve(ctx, rpcListener) }()
	go func() { done <- httpServer.Serve(ctx, httpListener, func() error { close(ready); return nil }) }()
	select {
	case <-ready:
	case err := <-done:
		stop()
		t.Fatal(errors.Join(err, <-done))
	}
	t.Cleanup(func() {
		stop()
		if err := errors.Join(<-done, <-done); err != nil {
			t.Error(err)
		}
	})
	return flowServer{fixture{ctx: ctx, store: store, operator: operator, issued: client.Task, socket: rpc.Socket(dir)}, engine, v}
}
