package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/desktop/supervise"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/anthropic"
	"github.com/bivlabs/biv/core/internal/provider/openai"
	"github.com/bivlabs/biv/core/internal/reminders"
	"github.com/bivlabs/biv/core/internal/removal"
	"github.com/bivlabs/biv/core/internal/serveenv"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/server/rpc"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/store/reservations"
	"github.com/bivlabs/biv/core/internal/turnvcs"
	"github.com/bivlabs/biv/core/internal/vcs"
	"github.com/bivlabs/biv/core/internal/videolook"
	p "github.com/bivlabs/biv/core/protocol"
)

func backends(httpClient *http.Client) map[provider.Name]provider.Backend {
	return map[provider.Name]provider.Backend{
		provider.OpenAI: openai.New(httpClient), provider.Anthropic: anthropic.New(httpClient),
	}
}

func (c command) core(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "init":
		if len(args) != 1 {
			return errUsage
		}
		if err := server.Prepare(c.directory); err != nil {
			return err
		}
		if err := control.Initialize(filepath.Join(c.directory, "control")); err != nil {
			return err
		}
		return c.print(struct {
			Initialized bool `json:"initialized"`
		}{true})
	case "start":
		if len(args) != 1 {
			return errUsage
		}
		return c.start(ctx)
	case "serve":
		if err := serveenv.Apply(); err != nil {
			return err
		}
		flags := flag.NewFlagSet("core serve", flag.ContinueOnError)
		flags.SetOutput(c.io.Err)
		fd := flags.Int("ready-fd", -1, "inherited readiness pipe")
		preparationFD := flags.Int("prepare-lock-fd", -1, "inherited shared preparation lock")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if len(flags.Args()) != 0 || (*preparationFD >= 0 && *preparationFD < 3) {
			return errUsage
		}
		return c.serve(ctx, *fd, *preparationFD)
	case "health":
		var status struct {
			Product string `json:"product"`
			Version int    `json:"version"`
			PID     int    `json:"pid"`
		}
		if err := c.client.Call(ctx, http.MethodGet, "/v1/health", nil, &status); err != nil {
			return err
		}
		return c.print(status)
	case "stop":
		return c.client.Call(ctx, http.MethodPost, "/v1/shutdown", nil, nil)
	case "recovery":
		if len(args) != 1 {
			return errUsage
		}
		var report server.RecoveryReport
		if err := c.client.Call(ctx, http.MethodGet, "/v1/recovery", nil, &report); err != nil {
			return err
		}
		return c.print(report)
	default:
		return errUsage
	}
}

func (c command) serve(ctx context.Context, fd, preparationFD int) (err error) {
	var preparation *os.File
	if preparationFD >= 0 {
		preparation = os.NewFile(uintptr(preparationFD), "biv-core-preparation")
		if preparation == nil {
			return fmt.Errorf("invalid preparation lock descriptor")
		}
		defer func() {
			if preparation != nil {
				err = errors.Join(err, preparation.Close())
			}
		}()
	}
	listener, rpcListener, release, err := server.ListenPair(c.directory)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, release()) }()
	statePath, err := resolveRuntimeStorage(ctx, c.directory)
	if err != nil {
		return err
	}
	authority, err := control.Open(filepath.Join(c.directory, "control"))
	if err != nil {
		return errors.Join(fmt.Errorf("open shared client authority metadata: %w", err), listener.Close())
	}
	defer func() { err = errors.Join(err, authority.Close()) }()
	if preparation != nil {
		if closeErr := preparation.Close(); closeErr != nil {
			return errors.Join(closeErr, listener.Close())
		}
		preparation = nil
	}
	coreCtx, stop := context.WithCancel(ctx)
	defer stop()
	httpClient := provider.NewHTTPClient()
	defer httpClient.CloseIdleConnections()
	adapters := backends(httpClient)
	state, err := openRuntimeState(coreCtx, c.directory, statePath, adapters)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, state.close()) }()
	helper, err := supervise.Listen(c.directory)
	if err != nil {
		return fmt.Errorf("prepare helper connection: %w", err)
	}
	defer func() { err = errors.Join(err, helper.Close()) }()
	auth, route, logins := state.auth, state.route, state.logins
	commits := new(core.CommitFeed)
	index := openThreadIndex(coreCtx, c.directory, c.io.Err)
	defer index.close()
	config := core.Config{Directory: c.directory, Log: c.io.Err, InstalledBrowser: true, State: state.engine, Backends: adapters, Credentials: auth, Control: authority, Commits: []*core.CommitFeed{commits, index.feed}, ConversationIndex: index.reader.Search}
	language, err := service.OpenLanguage(coreCtx, state.engine.Roster)
	if err != nil {
		return fmt.Errorf("read language preference: %w", err)
	}
	config.AdmitLanguage = language.Admit
	config.SetLanguage = language.Set
	pictures, err := service.OpenPicturesLocal(coreCtx, state.engine.Roster)
	if err != nil {
		return fmt.Errorf("read picture setting: %w", err)
	}
	config.PicturesLocal, config.SetPicturesLocal = pictures.On, pictures.Set
	config.VideoReader = videolook.Beside()
	logins.PageLanguage = language.Current
	turnvcs.Bind(&config, vcs.New())
	config.Helper = helper
	config.ExtTools, config.ExtHooks = state.extensions, state.extensions
	if config.Reminders, err = reminders.Open(c.directory); err != nil {
		return errors.Join(err, listener.Close())
	}
	defer func() { err = errors.Join(err, config.Reminders.Close()) }()
	removals, err := removal.Open(c.directory)
	if err != nil {
		return errors.Join(fmt.Errorf("open removed conversations: %w", err), listener.Close())
	}
	defer func() { err = errors.Join(err, removals.Close()) }()
	marks, err := removal.OpenMarks(c.directory, func(err error) { fmt.Fprintf(c.io.Err, "conversations marked not to keep: %v\n", err) })
	if err != nil {
		return errors.Join(fmt.Errorf("open conversations marked not to keep: %w", err), listener.Close())
	}
	defer func() { err = errors.Join(err, marks.Close()) }()
	config.RemovedRuns = map[core.RunID]bool{}
	for id, deleted := range removals.Runs() {
		config.RemovedRuns[core.RunID(id)] = deleted
	}
	remover := &service.ThreadRemoval{Registry: removals, Marks: marks, Now: time.Now}
	config.Conversations = remover
	reports := &service.ProblemReports{}
	config.ProblemReports = reports
	engine, err := core.New(coreCtx, config)
	if err != nil {
		return errors.Join(err, listener.Close())
	}
	reports.Runs, reports.Bodies = engine, engine.Diagnostics
	defer func() { err = errors.Join(err, engine.Close()) }()
	stopIndex := index.start(coreCtx, engine)
	defer stopIndex()
	route.Serve(func(backend provider.Backend) { engine.SetOAuthBackend(provider.Anthropic, backend) })
	httpServer := server.Server{Engine: engine, Access: auth, Stop: stop, Control: authority, Logins: logins, ClaudeCode: route}
	const legacyLanguage = present.English
	threads, search := service.NewHistoryReaders(engine, legacyLanguage, index.reader)
	threads.Language, threads.Pictures = language, pictures
	httpServer.ConversationIndex = search
	if httpServer.Executable, httpServer.ExecutableSHA256, err = server.CurrentExecutable(); err != nil {
		return errors.Join(fmt.Errorf("identify this executable: %w", err), listener.Close())
	}
	rpcServer := rpc.New(authority, rand.Text())
	if err := rpc.RegisterProcessCleanup(rpcServer, service.ProcessCleanup{Checks: threads.Checks}); err != nil {
		return fmt.Errorf("register process cleanup: %w", err)
	}
	if err := rpc.RegisterProcessFit(rpcServer, service.ProcessFit{Threads: threads}); err != nil {
		return fmt.Errorf("register process fit: %w", err)
	}
	threads.PreviewWindow = engine.Browser.Preview
	if err := rpc.RegisterPreview(rpcServer, threads); err != nil {
		return fmt.Errorf("register preview: %w", err)
	}
	store, records, err := reservations.Open(c.directory)
	if err != nil {
		return fmt.Errorf("open thread reservations: %w", err)
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	threads.Availability, threads.Durable, threads.Reminders = auth.Availability, store, config.Reminders
	if err := threads.Recover(coreCtx, records); err != nil {
		return fmt.Errorf("recover thread reservations: %w", err)
	}
	view, err := rpc.RegisterView(coreCtx, rpcServer, engine, commits, legacyLanguage, nil, threads.ReservedThreads()...)
	if err != nil {
		return fmt.Errorf("initialize connection view: %w", err)
	}
	defer func() { stop(); <-view.Done() }()
	if err := rpc.RegisterThreads(rpcServer, view, threads); err != nil {
		return fmt.Errorf("register thread operations: %w", err)
	}
	remover.Threads, threads.Leaving = threads, remover
	if index.reader != nil {
		remover.Index = index.reader.Indexer(engine)
	}
	remover.Publish = func(n p.ThreadRemoved, t *p.Thread) error { return rpc.PublishThreadRemoved(view, n, t) }
	rpc.RecordThreadRemovals(view, remover.Removals())
	if err := rpc.RegisterThreadLeave(rpcServer, view, remover); err != nil {
		return fmt.Errorf("register thread leave: %w", err)
	}
	if err := remover.Sweep(coreCtx); err != nil {
		fmt.Fprintf(c.io.Err, "removed conversations: %v\n", err)
	}
	defer remover.Start(coreCtx)()
	defer service.StartReminders(coreCtx, threads, config.Reminders, authority, time.Now,
		func(err error) { fmt.Fprintf(c.io.Err, "reminders: %v\n", err) })()
	uploads, err := service.NewUploads(coreCtx, threads, state.db)
	if err != nil {
		return fmt.Errorf("open upload receipts: %w", err)
	}
	if err := rpc.RegisterUpload(rpcServer, uploads); err != nil {
		return fmt.Errorf("register image uploads: %w", err)
	}
	accounts := service.NewAccounts(coreCtx, auth, logins, route)
	accounts.Language = language
	defer accounts.Close()
	if err := rpc.RegisterAccounts(rpcServer, view, accounts); err != nil {
		return fmt.Errorf("register accounts: %w", err)
	}
	stopModels, err := rpc.RegisterModels(coreCtx, rpcServer, view, service.Models{Roster: state.engine.Roster,
		Quota: &service.SubscriptionLimits{Engine: engine, Store: state.engine.Quota, Subscriptions: accounts.Subscriptions, Language: language, Now: time.Now}})
	if err != nil {
		return fmt.Errorf("register models: %w", err)
	}
	defer stopModels()
	computer := core.ComputerController(engine)
	helper.BindController(computer)
	if err := rpc.RegisterComputer(rpcServer, view, computer, c.directory); err != nil {
		return fmt.Errorf("register computer: %w", err)
	}
	rpcDone := make(chan error, 1)
	go func() { rpcDone <- rpcServer.Serve(coreCtx, rpcListener) }()
	defer func() { stop(); err = errors.Join(err, <-rpcDone) }()
	return httpServer.Serve(coreCtx, listener, func() error {
		if fd < 0 {
			return c.print(struct {
				Ready  bool   `json:"ready"`
				Socket string `json:"socket"`
			}{true, server.Socket(c.directory)})
		}
		file := os.NewFile(uintptr(fd), "biv-core-ready")
		if file == nil {
			return fmt.Errorf("invalid readiness descriptor")
		}
		_, err := file.WriteString("READY\n")
		closeErr := file.Close()
		if errors.Is(err, syscall.EPIPE) {
			err = nil
		}
		return errors.Join(err, closeErr)
	})
}
