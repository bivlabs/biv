package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/routes"
	"github.com/bivlabs/biv/core/internal/agent/scheduling"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core/admission"
	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/diagnostics"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/runtimes"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/policy"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/reminders"
	"github.com/bivlabs/biv/core/internal/research"
	"github.com/bivlabs/biv/core/internal/stateboot"
	"github.com/bivlabs/biv/core/internal/store/recordlog"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/internal/vcs"
	"github.com/bivlabs/biv/core/internal/videolook"
)

type Credentials interface {
	Get(context.Context, provider.Name, provider.AuthMode) (provider.Credential, error)
}

type StateStores = stateboot.Stores

type Config struct {
	BatchTrash            tools.BatchTrash                                `json:"-"`
	AdmitLanguage         func(context.Context, func(string) error) error `json:"-"`
	SetLanguage           func(context.Context, string) error             `json:"-"`
	OpenBrowserURL        func(context.Context, string) error             `json:"-"`
	Helper                desktop.Helper                                  `json:"-"`
	ExtHooks              extport.Hooks                                   `json:"-"`
	ExtTools              extport.Tools                                   `json:"-"`
	Directory             string
	Log                   io.Writer `json:"-"`
	InstalledBrowser      bool
	State                 *StateStores `json:"-"`
	Backends              map[provider.Name]provider.Backend
	Credentials           Credentials
	CheckRules            func(context.Context, RunID, provider.ToolCall, registry.Grant) error `json:"-"`
	Commits               []*CommitFeed                                                         `json:"-"`
	ConversationIndex     ConversationIndex                                                     `json:"-"`
	OAuthBackends         map[provider.Name]provider.Backend
	Control               *control.Store `json:"-"`
	ModelConcurrency      ModelConcurrency
	RetryBaseDelay        time.Duration
	PolicyRaceExitDelay   *time.Duration
	ProcessNotices        ProcessNoticeSchedule
	CommandOutputInterval time.Duration
	Clock                 func() time.Time
	Reminders             *reminders.Store                                                                       `json:"-"`
	Conversations         ConversationRemover                                                                    `json:"-"`
	ProblemReports        ProblemReporter                                                                        `json:"-"`
	RemovedRuns           map[RunID]bool                                                                         `json:"-"`
	TurnStart             func(context.Context, Run) (SavePoint, error)                                          `json:"-"`
	TurnEnd               func(context.Context, Run, SavePoint, string, vcs.Writes) (TurnRange, error)           `json:"-"`
	TurnUndo              func(context.Context, RunID, SavePoint, TurnRange) (TurnUndo, error)                   `json:"-"`
	TurnDiff              func(context.Context, SavePoint, TurnRange, int) (vcs.Diff, error)                     `json:"-"`
	TurnKeep              func(context.Context, Run, SavePoint, string, vcs.Writes) (vcs.Kept, error)            `json:"-"`
	TurnCopy              func(context.Context, Run, SavePoint, RunID, string, vcs.Writes) (vcs.WorkCopy, error) `json:"-"`
	CopyEnd               func(context.Context, Run, SavePoint, vcs.WorkCopy, string) (vcs.Kept, error)          `json:"-"`
	TurnCombine           func(context.Context, Run, SavePoint, []string) (vcs.Combined, error)                  `json:"-"`
	TrialRefs             vcs.TrialRefs                                                                          `json:"-"`
	MemoryProject         func(context.Context, string) string                                                   `json:"-"`
	ProjectHolds          func(context.Context, string, []vcs.Recorded) []string                                 `json:"-"`
	PicturesLocal         func() bool                                                                            `json:"-"`
	SetPicturesLocal      func(context.Context, bool) error                                                      `json:"-"`
	VideoReader           videolook.Reader                                                                       `json:"-"`
	SystemPython          *runtimes.PythonLookup                                                                 `json:"-"`
}

func (e *Engine) now() time.Time {
	if e.config.Clock != nil {
		return e.config.Clock().UTC()
	}
	return time.Now().UTC()
}

type activeRun struct {
	visited     browser.Visits
	journal     *journal
	cancel      context.CancelFunc
	ctx         context.Context
	releaseAuth func()
	private     map[string]chan []byte
}

func New(ctx context.Context, config Config) (_ *Engine, err error) {
	s := config.State
	if s == nil || s.Memory == nil || s.Roster == nil || s.Quota == nil || s.Drafts == nil || !s.Skills.Configured() {
		return nil, fmt.Errorf("%w: Config.State requires all five state stores", ErrInvalid)
	}
	if slices.Contains(config.Commits, nil) {
		return nil, fmt.Errorf("%w: nil commit feed", ErrInvalid)
	}
	config.Commits = slices.Clone(config.Commits)
	if config.PolicyRaceExitDelay != nil {
		delay := *config.PolicyRaceExitDelay
		if delay < 0 {
			return nil, fmt.Errorf("%w: policy race exit delay cannot be negative", ErrInvalid)
		}
		config.PolicyRaceExitDelay = &delay
	}
	snapshot, err := newToolSnapshot()
	if err != nil {
		return nil, fmt.Errorf("register built-in tools: %w", err)
	}
	directory := filepath.Join(config.Directory, "runs")
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, fmt.Errorf("create run directory: %w", err)
	}
	root, cancel := context.WithCancel(ctx)
	scheduler, err := scheduling.New(root, config.ModelConcurrency, time.Now)
	if err != nil {
		cancel()
		return nil, err
	}
	e := &Engine{toolSnapshot: snapshot, config: config, ctx: root, cancel: cancel, runs: make(map[RunID]*activeRun),
		requests: make(map[string]RunID),
		effects:  make(map[RunID]bool), graphs: make(map[string]*graphRun), effectChanged: make(chan struct{}),
		runsChanged: make(chan struct{}), queuesChanged: make(chan struct{}), queues: make(map[string]*followQueue),
		goals: make(map[string]*goalJournal), scheduler: scheduler, removed: maps.Clone(config.RemovedRuns)}
	var availability func(provider.Name, provider.AuthMode) string
	if owner, ok := config.Credentials.(interface {
		Availability(provider.Name, provider.AuthMode) string
	}); ok {
		availability = owner.Availability
	}
	e.routes = routes.New(config.Backends, config.OAuthBackends, e.now, availability)
	e.Skills, e.Roster, e.Quota, e.Memory, e.Drafts = s.Skills, s.Roster, s.Quota, s.Memory, s.Drafts
	e.LSP = lsp.NewWithAdmission(root, admission.New(admission.Limits{
		Total: 8, PerWorkspace: 2, QueueTotal: 64, QueuePerWorkspace: 16,
	}))
	e.CodeMap = lsp.NewCodeMap(e.LSP, lsp.CodeMapConfig{Languages: lsp.DefaultLanguages,
		Find: lsp.ManagedFind(filepath.Join(config.Directory, "language-servers")),
		Now:  time.Now, Idle: codeMapIdle, PerWorkspace: 2})
	go reapCodeMap(root, e.CodeMap)
	e.Research = research.New()
	e.Browser = browser.NewWithAdmission(root, filepath.Join(config.Directory, "browser"), admission.New(admission.Limits{
		Total: 2, PerWorkspace: 1, QueueTotal: 64, QueuePerWorkspace: 16,
	}))
	e.Browser.Installed = config.InstalledBrowser
	if err := e.Browser.ClearShared(); err != nil && config.Log != nil {
		fmt.Fprintf(config.Log, "clear the shared browser window: %v\n", err)
	}
	e.Policies, err = policy.Open(filepath.Join(config.Directory, "policies"))
	if err != nil {
		cancel()
		return nil, errors.Join(err, e.LSP.Close(), e.Browser.Close())
	}
	releases, err := openReleases(config.Directory)
	if err != nil {
		cancel()
		return nil, errors.Join(err, e.LSP.Close(), e.Browser.Close())
	}
	e.recovery.registry = releases
	e.Processes, err = processes.NewWithAdmission(root, filepath.Join(config.Directory, "processes"), admission.New(admission.Limits{
		Total: 64, PerWorkspace: 16, QueueTotal: 64, QueuePerWorkspace: 16,
	}), releases.problems("process"))
	if err != nil {
		cancel()
		return nil, errors.Join(err, e.LSP.Close(), e.Browser.Close(), releases.close())
	}
	ready := false
	defer func() {
		if !ready {
			cancel()
			err = errors.Join(err, e.Processes.Close(), releases.close())
			err = errors.Join(err, e.LSP.Close())
			err = errors.Join(err, e.Browser.Close())
			if e.Memory != nil {
				err = errors.Join(err, e.Memory.Close())
			}
			if e.Intents != nil {
				err = errors.Join(err, e.Intents.Close())
			}
			for _, run := range e.runs {
				err = errors.Join(err, run.journal.close())
			}
			for _, q := range e.queues {
				err = errors.Join(err, q.file.Close())
			}
			for _, goal := range e.goals {
				err = errors.Join(err, goal.file.Close())
			}
		}
	}()
	e.Intents, err = intents.Open(filepath.Join(config.Directory, "intents.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("open shared intent metadata: %w", err)
	}
	e.Images, err = images.Open(filepath.Join(config.Directory, "images"))
	if err != nil {
		return nil, err
	}
	e.Diagnostics, err = diagnostics.Open(filepath.Join(config.Directory, "diagnostics"))
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, fmt.Errorf("list journals: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".jsonl" ||
			releases.releases[releaseKey("run", strings.TrimSuffix(entry.Name(), ".jsonl"))] != nil {
			continue
		}
		j, err := openRunJournal(filepath.Join(directory, entry.Name()))
		if corruption, ok := err.(*recordlog.Corruption); ok {
			e.noteProblem(corruption.Problem)
			continue
		}
		if err != nil {
			return nil, err
		}
		if j != nil {
			e.runs[j.run.ID] = &activeRun{journal: j}
			e.requests[j.run.Request.RequestID] = j.run.ID
			j.setCommitFeeds(config.Commits)
		}
	}
	for _, problem := range e.Processes.Problems() {
		e.noteProblem(problem)
	}
	for _, problem := range releases.problems("run") {
		e.reserveReleased(problem)
	}
	for _, active := range e.runs {
		j := active.journal
		j.mu.Lock()
		j.approvalLife.now = e.now
		err := settleProtectedLocked(j, true, false)
		j.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if j.run.State == Running {
			run := j.run
			run.State, run.Error = Interrupted, "core stopped before this run finished; inspect unknown tool effects before continuing"
			run.Progress = treeStopProgress(e, run)
			if err := j.append(Event{Kind: "state", Run: &run}); err != nil {
				return nil, err
			}
		}
	}
	if err := e.recoverGraphsLocked(); err != nil {
		return nil, err
	}
	if err := e.loadQueues(); err != nil {
		return nil, fmt.Errorf("open queue orchestration metadata: %w", err)
	}
	if err := e.loadGoals(); err != nil {
		return nil, fmt.Errorf("open goal orchestration metadata: %w", err)
	}
	ready = true
	e.mu.Lock()
	for _, q := range e.queues {
		e.startQueueLocked(q)
	}
	e.mu.Unlock()
	sweepTrials(e)
	return e, nil
}

func (e *Engine) SetOAuthBackend(name provider.Name, backend provider.Backend) {
	e.routes.SetOAuthBackend(name, backend)
}

func (e *Engine) Snapshot(id RunID, after uint64) (Run, []Event, <-chan struct{}, error) {
	e.mu.Lock()
	if e.quarantinedRunLocked(id) {
		e.mu.Unlock()
		return Run{}, nil, nil, ErrQuarantined
	}
	active, ok := e.runs[id]
	e.mu.Unlock()
	if !ok {
		return Run{}, nil, nil, ErrNotFound
	}
	return active.journal.snapshot(after)
}

func (e *Engine) Status(id RunID) (Run, <-chan struct{}, error) {
	e.mu.Lock()
	if e.quarantinedRunLocked(id) {
		e.mu.Unlock()
		return Run{}, nil, ErrQuarantined
	}
	active, ok := e.runs[id]
	e.mu.Unlock()
	if !ok {
		return Run{}, nil, ErrNotFound
	}
	run, changed := active.journal.state()
	return run, changed, nil
}

func (e *Engine) CheckExecutionWorkspace(workspace string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrClosed
	}
	return e.checkWorkspaceAvailableLocked(workspace)
}

func (e *Engine) Event(id RunID, sequence uint64) (Run, Event, error) {
	e.mu.Lock()
	if e.quarantinedRunLocked(id) {
		e.mu.Unlock()
		return Run{}, Event{}, ErrQuarantined
	}
	active, ok := e.runs[id]
	e.mu.Unlock()
	if !ok {
		return Run{}, Event{}, ErrNotFound
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	event, err := j.eventLocked(sequence)
	return snapshotRun(j.run), event, err
}

func (e *Engine) EventBatch(id RunID, after uint64) (Run, []Event, <-chan struct{}, error) {
	e.mu.Lock()
	if e.quarantinedRunLocked(id) {
		e.mu.Unlock()
		return Run{}, nil, nil, ErrQuarantined
	}
	active, ok := e.runs[id]
	e.mu.Unlock()
	if !ok {
		return Run{}, nil, nil, ErrNotFound
	}
	return active.journal.batch(after)
}

func (e *Engine) List() []Run {
	e.mu.Lock()
	defer e.mu.Unlock()
	runs := make([]Run, 0, len(e.runs))
	for _, active := range e.runs {
		run, _ := active.journal.state()
		runs = append(runs, run)
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].CreatedAt.Before(runs[j].CreatedAt) })
	return runs
}

func (e *Engine) Cancel(id RunID) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrClosed
	}
	if e.quarantinedRunLocked(id) {
		return ErrQuarantined
	}
	active, ok := e.runs[id]
	if !ok {
		return ErrNotFound
	}
	return e.cancelLocked(id, active)
}

func StopOnce(ctx context.Context, e *Engine, id RunID) (Event, error) {
	m := mutationFrom(ctx)
	if m == nil {
		return Event{}, ErrInvalid
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return Event{}, ErrClosed
	}
	if e.quarantinedRunLocked(id) {
		return Event{}, ErrQuarantined
	}
	active := e.runs[id]
	if active == nil {
		return Event{}, ErrNotFound
	}
	j := active.journal
	j.mu.Lock()
	if old, found, err := j.receiptLocked("mutation", m.Key); found || err != nil {
		j.mu.Unlock()
		return old, err
	}
	if err := ctx.Err(); err != nil {
		j.mu.Unlock()
		return Event{}, err
	}
	intent := Event{Kind: "stop_requested"}
	if run := j.run; run.Request.Loop.Version == 1 && run.Attendance == "unattended" && run.Depth == 0 {
		j.mu.Unlock()
		intent.Text = treeStopTargets(e, run)
		j.mu.Lock()
	}
	event, err := permitFrom(ctx).appendLocked(j, intent)
	j.mu.Unlock()
	if err != nil {
		return Event{}, err
	}
	if err := e.cancelLocked(id, active); err != nil {
		if saveErr := j.append(Event{Kind: "stop_unconfirmed", Text: err.Error()}); saveErr != nil {
			return event, errors.Join(err, saveErr)
		}
	}
	return event, nil
}

func (e *Engine) cancelLocked(id RunID, active *activeRun) error {
	run, _ := active.journal.state()
	if run.ParentRunID == "" {
		key := QueueKey{Workspace: run.Request.Workspace, SessionID: run.SessionID}
		if q := e.queues[queueName(key)]; q != nil {
			head, _ := sessionHeadLocked(e.runs, key)
			if head.ID == id {
				policy := q.policy
				policy.Paused, policy.Reason = true, "operator stopped run "+string(id)
				if _, err := q.setHold("paused: "+policy.Reason, &policy); err != nil {
					return err
				}
			}
		}
	}
	j := active.journal
	j.mu.Lock()
	err := settleProtectedLocked(j, true, true)
	if j.run.State == NeedsAnswer || j.run.State == AnswerReady {
		held := j.run
		held.State = Cancelled
		_, terminalErr := j.appendLocked(Event{Kind: "state", Run: &held})
		err = errors.Join(err, terminalErr)
	}
	if active.cancel != nil {
		active.cancel()
	}
	j.mu.Unlock()
	e.Processes.CancelRun(string(id))
	e.cancelChildrenLocked(id)
	return errors.Join(err, j.flush())
}

func (e *Engine) Close() error {
	e.mu.Lock()
	e.closed = true
	if e.config.ExtHooks != nil {
		var heads []*extport.RunHooks
		for _, active := range sessionHeadsLocked(e.runs, "") {
			heads = append(heads, boundHeadHooks(active))
		}
		e.mu.Unlock()
		extport.EndSessions(e.ctx, heads, "shutdown")
		e.mu.Lock()
	}
	e.cancel()
	close(e.queuesChanged)
	e.queuesChanged = make(chan struct{})
	for _, q := range e.queues {
		close(q.changed)
		q.changed = make(chan struct{})
	}
	for _, goal := range e.goals {
		close(goal.changed)
		goal.changed = make(chan struct{})
	}
	e.mu.Unlock()
	e.workers.Wait()
	for _, active := range e.runs {
		active.releaseCredential()
	}
	result := errors.Join(e.Processes.Close(), e.Memory.Close(), e.Intents.Close(), e.LSP.Close(), e.Browser.Close(),
		e.recovery.registry.close())
	for _, active := range e.runs {
		result = errors.Join(result, active.journal.close())
	}
	for _, q := range e.queues {
		result = errors.Join(result, q.file.Close())
	}
	for _, goal := range e.goals {
		result = errors.Join(result, goal.file.Close())
	}
	return result
}
