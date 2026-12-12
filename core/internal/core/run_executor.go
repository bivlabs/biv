package core

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/desktop/desktoptools"
	"github.com/bivlabs/biv/core/internal/documents"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/reminders"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/gate"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

func (e *Engine) workspaceTools(workspace string) tools.Executor {
	executor := tools.Executor{Workspace: workspace}
	if e.config.Directory == "" {
		return executor
	}
	data := filepath.Clean(e.config.Directory)
	tokens := deliveredTokens(data)
	profile, helper := filepath.Join(data, "browser", "biv"), filepath.Join(data, "helper")
	executor.Secrets = append([]string{
		filepath.Join(data, "credentials"), filepath.Join(data, "control"), filepath.Join(data, "ext"), profile, helper,
	}, tokens...)
	executor.Protected = append([]string{data, profile, helper}, tokens...)
	return executor
}

func PreviewFile(e *Engine, workspace, name string, limit int) ([]byte, error) {
	return e.workspaceTools(workspace).PreviewFile(name, limit)
}

func (e *Engine) runExecutor(ctx context.Context, j *journal, run Run, request Request) (runTools, tools.Executor) {
	runtime := runTools{engine: e, run: run}
	executor := e.workspaceTools(copiedWorkspace(j, run, request.Workspace))
	executor.ExecutionPath, executor.Policy = run.ExecutionPath, tools.Policy{Write: request.AllowWrite, Exec: request.AllowExec}
	executor.NewCommandCapture = j.newCommandCapture
	executor.Processes = e.Processes
	executor.ProcessOwner = processes.Owner{
		RunID: string(run.ID), SessionID: string(run.SessionID), Workspace: executor.Workspace, ExecutionPath: run.ExecutionPath}
	executor.Policy.WriteScope = taskWriteScope(run)
	executor.CommandObservation = request.Evidence == nil
	executor.RecordGitRevert, executor.LoopTools = request.Loop.Version == 1, request.Loop.Version == 1
	executor.BaselineFile = runtime.baselineFile
	installRunCommandReceipts(ctx, j, run, &executor)
	if request.AllowWrite {
		e.observeFileWrites(ctx, j, run, &executor, request.Goal == nil && request.Evidence == nil)
	}
	executor.OutputInterval = e.config.CommandOutputInterval
	executor.CommandOutput = func(callID string, tail []byte, total int64) error {
		return j.append(Event{Kind: "command_output", CommandOutput: &CommandOutput{ToolCallID: callID,
			Tail: strings.ToValidUTF8(string(tail), "\uFFFD"), Bytes: total}})
	}
	executor.Replacing = func(callID, before string) {
		lines := markerLines(before)
		j.mu.Lock()
		defer j.mu.Unlock()
		if j.replaced == nil {
			j.replaced = map[string]map[string]int{}
		}
		j.replaced[callID] = lines
	}
	executor.Pictures = func(callID string, pictures []documents.Picture) error {
		return e.attachPictures(ctx, run, request.Workspace, callID, pictures)
	}
	executor.VideoReader = e.config.VideoReader
	return runtime, executor
}

func (e *Engine) attachPictures(ctx context.Context, run Run, workspace, callID string, pictures []documents.Picture) error {
	refs := make([]images.Ref, 0, len(pictures))
	for _, picture := range pictures {
		ref, err := e.Images.PutScoped(ctx, workspace, picture.Name, picture.Data)
		if err != nil {
			return err
		}
		refs = append(refs, ref)
	}
	e.resultImages.put(run.ID, callID, refs)
	return nil
}

type registryInputs struct {
	workspace tools.Executor
	runtime   runtools.View
}

type boundRunTools struct {
	runTools
	computer  *desktop.Turn
	gate      gate.Gate
	workspace tools.Executor
	*registry.Bound[tools.Assessment]
}

type toolSnapshot = registry.Snapshot[registryInputs, tools.Assessment]

func ToolItemKindLookup(e *Engine) func(string) protocol.ItemKind {
	return e.toolSnapshot.ItemKind
}

func newToolSnapshot() (toolSnapshot, error) {
	reg := registry.New[registryInputs, tools.Assessment]()
	specs := tools.WorkspaceSpecs(func(i registryInputs) tools.Executor { return i.workspace })
	specs = append(specs, runtools.Specs(func(i registryInputs) runtools.View { return i.runtime })...)
	example := runTools{run: Run{Request: declarationRequest()}}
	if err := reg.Register(registryInputs{runtime: runtimeToolView(example, nil, tools.Executor{}.Assess, true, true)}, specs...); err != nil {
		return toolSnapshot{}, err
	}
	return reg.Snapshot(), nil
}

func declarationRequest() Request {
	return Request{
		Mode: "work", Loop: LoopRequest{Version: 1}, MaxTasks: 2, MemoryScope: "all", AllowMemoryWrite: true,
		Research: true, CodeMap: true, AllowExec: true, AllowWrite: true, SourceRunID: "example",
		Evidence: &evidence.Scope{}, AutoSkills: &AutoSkillPolicy{},
		Browser: &browser.Policy{Modes: []string{"search", "fresh", "profile", "local", "dev"}},
	}
}

func (r runTools) bind(executor tools.Executor) (boundRunTools, error) {
	return r.bindSnapshot(executor, r.engine.toolSnapshot)
}

func (r runTools) bindOffer(ctx context.Context, executor tools.Executor, j *journal, state *contextState) (boundRunTools, error) {
	q, port := r.run.Request, r.engine.config.ExtTools
	cfg, snap := r.engine.config, r.engine.toolSnapshot
	var err error
	if requiresOwnerPairing(r.run) && !runPaired(ctx, r.run) {
		r.run.Request.Unattended = true
	}
	if set := cfg.SetLanguage; set != nil && q.Loop.Version == 1 && !r.run.Request.unattended() && r.run.ParentRunID == "" {
		if snap, err = runtools.BindLanguage(snap, set); err != nil {
			return boundRunTools{}, err
		}
	}
	if snap, err = bindPicturesLocal(r, snap); err != nil {
		return boundRunTools{}, err
	}
	preview := new(boundRunTools)
	if q.Loop.Version == 1 && r.run.ParentRunID == "" {
		if snap, err = runtools.BindApprovalPreview(snap, approvalPreview(preview)); err != nil {
			return boundRunTools{}, err
		}
		if snap, err = runtools.BindNameConversation(snap, renameConversation(r.engine, r.run)); err != nil {
			return boundRunTools{}, err
		}
		if snap, err = runtools.BindChooseModel(snap, modelChooser(r.engine, r.run)); err != nil {
			return boundRunTools{}, err
		}
		if snap, err = runtools.BindPlanPage(snap); err != nil {
			return boundRunTools{}, err
		}
	}
	if q.Loop.Version == 1 && r.run.ParentRunID == "" && cfg.Reminders != nil && q.Reminder == nil {
		if snap, err = runtools.BindReminders(snap, runtools.ReminderScope{Store: cfg.Reminders, Workspace: q.Workspace,
			Conversation: string(r.run.SessionID), Run: string(r.run.ID), Now: r.engine.now, Zone: reminders.LocalZone}); err != nil {
			return boundRunTools{}, err
		}
	}
	if q.Loop.Version == 1 && r.run.ParentRunID == "" && cfg.Conversations != nil && q.Reminder == nil && !q.Unattended && r.run.Attendance != protocol.Unattended {
		if snap, err = runtools.BindRemoveConversation(snap, conversationRemoval(cfg.Conversations, r.run)); err != nil {
			return boundRunTools{}, err
		}
	}
	if q.Loop.Version == 1 && r.run.ParentRunID == "" && cfg.ProblemReports != nil && q.Reminder == nil {
		if snap, err = runtools.BindProblemReport(snap, problemReport(cfg.ProblemReports, r.run)); err != nil {
			return boundRunTools{}, err
		}
	}
	if q.Loop.Version == 1 && port != nil {
		scope := extensionScope(j, r.run)
		scope.Question, scope.DataDir, scope.Write, scope.HookLoader = r.questionTool, r.engine.config.Directory, q.AllowWrite && !requiresOwnerPairing(r.run), r.engine.config.ExtHooks
		if q.PrivateValues && !scope.Unattended && r.run.ParentRunID == "" {
			scope.PrivateValue = func(ctx context.Context, ask extport.PrivateAsk) ([]byte, error) { return privateValueAsk(ctx, r, ask) }
		}
		if snap, err = extport.Bind(ctx, snap, port, scope, state.outside, q.RefreshExtTools, &state.force,
			func(kind, digest string) error { return j.append(Event{Kind: kind, Text: digest}) }); err != nil {
			return boundRunTools{}, err
		}
	}
	var computer *desktoptools.Handlers
	if q.Loop.Version == 1 && !r.run.Request.unattended() && cfg.Helper != nil {
		ask := desktoptools.Question(r.questionTool)
		computer = &desktoptools.Handlers{Turn: r.engine.computer.Turn(cfg.Helper, cfg.Directory, string(r.run.SessionID)),
			Consent: cfg.State.Consent, Question: ask, Put: func(ctx context.Context, name string, data []byte) (images.Ref, error) {
				return r.engine.Images.PutScoped(ctx, q.Workspace, name, data)
			}, Attach: func(callID string, ref images.Ref) { r.engine.resultImages.put(r.run.ID, callID, []images.Ref{ref}) }}
		computer.Turn.Notice = j.computerNotice
		if snap, err = desktoptools.Bind(snap, computer); err != nil {
			return boundRunTools{}, err
		}
	}
	b, err := bindLoopBatch(r, executor, snap)
	if err == nil {
		if q.ToolMask != nil || q.ToolsOff != nil {
			registry.Narrow(b.Bound, offerKeeps(q, b.Bound))
		}
		b.gate = b.gate.ForLoop(loopTree(r.engine, r.run), q.Workspace)
		bindBrowserGate(&b.gate.Ports, r)
		if computer != nil {
			b.computer = computer.Turn
			b.gate.Ports.ResolveTarget = computer.Assess
		}
		j.hooks.ToolGate(&b.gate.Ports, b.Bound)
		*preview = b
	}
	return b, err
}

var (
	runLocalTools = []string{"preview_approvals", "language_set", "name_conversation", "choose_model", "show_plan_page",
		"set_reminder", "list_reminders", "change_reminder", "remove_conversation", "computer_apps", "computer_observe", desktoptools.Act,
		"file_batch", "add_service", "add_plugin", "list_extensions", "write_problem_report", runtools.PicturesLocalName}
	hostedTools  = []string{"search_web", "image_generation"}
	builtinTools struct {
		once sync.Once
		snap toolSnapshot
		err  error
	}
)

func parseToolMask(r *Request) error {
	if err := parseToolsOff(r); err != nil || r.ToolMask == nil {
		return err
	}
	names := r.ToolMask.Tools
	if len(names) > protocol.MaxTurnTools {
		return fmt.Errorf("%w: a request names at most %d tools", ErrInvalid, protocol.MaxTurnTools)
	}
	builtinTools.once.Do(func() { builtinTools.snap, builtinTools.err = newToolSnapshot() })
	snap, err := builtinTools.snap, builtinTools.err
	if err != nil {
		return err
	}
	for i, name := range names {
		if !protocol.ValidToolName(name) || slices.Contains(names[:i], name) {
			return fmt.Errorf("%w: each tool is named once, in letters, digits, _ and -", ErrInvalid)
		}
		if _, ok := snap.Lookup(name); !ok && !slices.Contains(runLocalTools, name) &&
			!slices.Contains(hostedTools, name) && !strings.HasPrefix(name, "mcp__") {
			return fmt.Errorf("%w: unknown tool %q", ErrInvalid, name)
		}
	}
	r.ToolMask = &ToolMask{Tools: slices.Clone(names)}
	return nil
}

func parseToolsOff(r *Request) error {
	if r.ToolsOff == nil {
		return nil
	}
	groups := r.ToolsOff.Groups
	if len(groups) == 0 {
		return fmt.Errorf("%w: a request leaves out at least one tool group", ErrInvalid)
	}
	for i, group := range groups {
		if !protocol.ToolGroup(group) || slices.Contains(groups[:i], group) {
			return fmt.Errorf("%w: unknown or repeated tool group %q", ErrInvalid, group)
		}
	}
	r.ToolsOff = &ToolsOff{Groups: slices.Clone(groups)}
	return nil
}

func offerKeeps[A any](q Request, b *registry.Bound[A]) func(string) bool {
	return func(name string) bool {
		op, err := b.Resolve(name)
		return err == nil && q.ToolMask.Allows(name) && !q.ToolsOff.drops(name, op.Source, op.Effects, op.Opaque)
	}
}

func approvalPreview(b *boundRunTools) func(context.Context, []provider.ToolCall) any {
	return func(ctx context.Context, steps []provider.ToolCall) any {
		policy := func(name string) gate.Policy { return toolPolicy(ctx, b.runTools, name) }
		notOffered := func(name string) string {
			switch _, err := b.Resolve(name); {
			case err != nil:
				return "unknown_tool"
			case !slices.ContainsFunc(b.Definitions(), func(d provider.Tool) bool { return d.Name == name }):
				return "not_offered"
			}
			return ""
		}
		return gate.Preview(ctx, b.gate, policy, notOffered, steps)
	}
}

func toolPolicy(ctx context.Context, r runTools, name string) gate.Policy {
	q := r.run.Request
	return gate.Policy{ApprovalPolicy: actionPolicy(q.ApprovalPolicy, name), Unattended: (q.Unattended || requiresOwnerPairing(r.run)) && !runPaired(ctx, r.run),
		DeclaredRoot: r.run.ParentRunID == "" && requiresOwnerPairing(r.run), Child: r.run.ParentRunID != "", AgentClient: q.AgentClient, AllowWrite: q.AllowWrite, AllowExec: q.AllowExec}
}

func loopTree(e *Engine, run Run) bool {
	if run.Request.Loop.Version == 1 {
		return true
	}
	if run.RootRunID == "" || run.RootRunID == run.ID {
		return false
	}
	e.mu.Lock()
	root := e.runs[run.RootRunID]
	e.mu.Unlock()
	if root == nil {
		return false
	}
	r, _ := root.journal.state()
	return r.Request.Loop.Version == 1
}

func bindLoopPorts(r boundRunTools, g *gate.Gate) {
	if r.run.Request.Loop.Version == 1 {
		g.Ports.CheckRules = r.checkBoundLoop
		g.Ports.ConfirmWork = func(ctx context.Context, call provider.ToolCall, grant registry.Grant) error {
			return confirmWork(ctx, r.runTools, call, grant)
		}
	} else if r.run.Request.ReadShare > 0 {
		g.Ports.CheckRules = func(ctx context.Context, call provider.ToolCall, _ registry.Grant) error {
			return helperReserveLookup(ctx, r.runTools, call)
		}
	}
	if loopTree(r.engine, r.run) {
		g.Ports.Replacement = r.workspace.PrepareReplacement
	}
}

func extensionScope(j *journal, run Run) extport.Scope {
	return extport.Scope{Language: run.DisplayLanguage, Thread: string(run.SessionID), Workspace: run.Request.Workspace, Unattended: run.Request.unattended() || requiresOwnerPairing(run), Notice: func(n protocol.ExtensionNotice, text string) error {
		return j.append(Event{Kind: "ext_notice", Extension: &n, Text: text})
	}}
}

func (r boundRunTools) checkBoundLoop(ctx context.Context, call provider.ToolCall, grant registry.Grant) error {
	if err := r.checkLoop(ctx, call, grant); err != nil {
		return err
	}
	if call.Name == "browser_act" && publicActs(r.run.Request) && r.maskedPage() {
		j, err := r.activeJournal()
		if err != nil {
			return err
		}
		j.mu.Lock()
		defer j.mu.Unlock()
		if j.index.loop.brief == 0 || j.index.loop.kind != looprules.Change {
			return fmt.Errorf("%w: set a change brief before acting on a public website", tools.ErrPermission)
		}
		return nil
	}
	op, err := r.Resolve(call.Name)
	computerAct := call.Name == desktoptools.Act && op.Source.Kind == registry.Builtin
	if err != nil || (!computerAct && op.Source.Kind != registry.MCP) {
		return nil
	}
	j, err := r.activeJournal()
	if err != nil {
		return err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if computerAct && (j.index.loop.brief == 0 || j.index.loop.kind != looprules.Change) {
		return fmt.Errorf("%w: use set_brief with a change brief before a computer action", tools.ErrPermission)
	}
	if j.index.loop.brief == 0 {
		return fmt.Errorf("%w: use set_brief before calling an outside tool", tools.ErrPermission)
	}
	if op.Effects&registry.Irreversible != 0 && j.index.loop.kind != looprules.Change {
		return fmt.Errorf("%w: this destructive outside tool requires a change brief", tools.ErrPermission)
	}
	return nil
}

func (r runTools) bindSnapshot(executor tools.Executor, snapshot toolSnapshot) (boundRunTools, error) {
	cfg := r.engine.config
	changes := savesTurn(cfg, r.run) && cfg.TurnUndo != nil
	keep := changes && cfg.TurnKeep != nil
	bound, err := snapshot.Bind(registryInputs{executor, runtimeToolView(r, r.engine.goalLeadGrants(r.run), executor.Assess, changes, keep)})
	if err != nil {
		return boundRunTools{}, err
	}
	b := boundRunTools{runTools: r, workspace: executor, Bound: bound}
	b.gate = b.toolGate()
	return b, nil
}

func runtimeToolView(r runTools, lead *GoalGrants, assess func(context.Context, provider.ToolCall) tools.Assessment, changes, keep bool) runtools.View {
	q := r.run.Request
	recall := func(run runtools.Handler) runtools.Handler {
		return func(ctx context.Context, call provider.ToolCall) (string, error) {
			if recallCall(call.Name) {
				if err := r.recallBudget(); err != nil {
					return "", err
				}
			}
			return run(ctx, call)
		}
	}
	browser := runBrowserDefinitions(r.run)
	return runtools.View{
		TaskDefinitions: taskDefinitions(r.run, lead),
		TaskList:        r.taskList, TaskStatus: r.taskStatus(false), TaskSend: r.taskSend,
		TaskSpawn: r.taskSpawn, TaskTeam: r.taskTeam, TaskGraph: r.taskGraph,
		TaskGraphStatus: r.graphTool(r.engine.Graph), TaskGraphCancel: r.graphTool(r.engine.CancelGraph),
		TaskWait: r.taskStatus(true), TaskCancel: r.taskCancel,
		Memory:           runtools.Family{Definitions: runtools.MemoryDefinitions(q.MemoryScope, q.AllowMemoryWrite), Run: recall(r.memoryTool)},
		Input:            runtools.Family{Definitions: inputDefinitions(q), Run: r.readInput},
		Conversation:     runtools.Family{Definitions: conversationDefinitions(q), Run: recall(r.conversationTool)},
		SourceEvent:      runtools.Family{Definitions: sourceEventDefinitions(q), Run: recall(r.readRunEvent)},
		CommandOutput:    runtools.Family{Definitions: []provider.Tool{commandRangeDefinition}, Run: r.readCommandOutput},
		EvidenceFile:     runtools.Family{Definitions: evidenceFileDefinitions(q), Run: r.readEvidenceFile},
		EvidenceManifest: runtools.Family{Definitions: evidenceManifestDefinitions(q), Run: r.readEvidenceManifest},
		Skill:            runtools.Family{Definitions: skillDefinitions(q), Run: r.skillTool},
		Selection:        runtools.Family{Definitions: skillSelectionDefinitions(q), Run: r.selectSkills},
		Question: runtools.Family{Definitions: loopQuestionDefinitions(r.run), Run: func(ctx context.Context, call provider.ToolCall) (string, error) {
			return r.askQuestion(ctx, call, true)
		}},
		Research:   runtools.Family{Definitions: researchDefinitions(q), Run: r.readSource},
		Browse:     runtools.Family{Definitions: browser, Run: r.browse},
		HTML:       runtools.Family{Definitions: browser, Run: r.observeHTML},
		Page:       runtools.Family{Definitions: browser, Run: r.browserPage},
		LSP:        runtools.Family{Definitions: lspDefinitions(r.run), Run: r.lspTool},
		Loop:       runtools.Family{Definitions: runtools.LoopDefinitions(q.Loop.Version == 1), Run: r.loopTool},
		Changes:    runtools.Family{Definitions: runtools.ChangeDefinitions(changes, q.AllowWrite, keep), Run: r.changeTool},
		AllowsMode: func(mode string) bool { return q.Browser != nil && q.Browser.Allows(mode) }, Assess: assess,
	}
}

func (r runTools) computerNotice(n protocol.ComputerNotice) error {
	if r.run.Request.Loop.Version != 1 {
		return nil
	}
	j, err := r.activeJournal()
	if err != nil {
		return err
	}
	return j.computerNotice(n)
}

func (j *journal) computerNotice(n protocol.ComputerNotice) error {
	return j.append(Event{Kind: "computer_notice", Computer: &n})
}
