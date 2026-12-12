package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"

	"github.com/bivlabs/biv/internal/attachments"
	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
	"github.com/bivlabs/biv/internal/skillsoff"
)

const (
	unifiedWorkMaxTasks  = 4
	unifiedWorkTaskTurns = 128
)

func (c command) submit(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	var request protocol.Request
	var planOnly bool
	if args[0] == "run" {
		flags.BoolVar(&planOnly, "plan", false, "investigate and return a plan without implementing it")
	}
	flags.StringVar(&request.Provider, "provider", "", "openai or anthropic (required without --model-slot)")
	flags.StringVar(&request.Auth, "auth", "", "api-key or oauth (required without --model-slot; never automatically switched)")
	flags.StringVar(&request.Model, "model", "", "explicit provider model identifier (required without --model-slot)")
	flags.StringVar(&request.ModelSlot, "model-slot", "", "Biv Core model slot: the engine picks its subscription route by plan limits")
	flags.StringVar(&request.Prompt, "prompt", "", "task text")
	flags.BoolVar(&request.Research, "research", false, "enable bounded unauthenticated public HTTPS source reads")
	var browser protocol.BrowserPolicy
	flags.Func("browser", "explicit browser mode: search, fresh, local HTML observation, or dev (Work with --allow-exec: the dev server the run starts); repeatable (default: the engine's page modes)", func(mode string) error {
		browser.Modes = append(browser.Modes, mode)
		return nil
	})
	flags.StringVar(&browser.Caller, "browser-caller", "biv", "declared research caller (not authenticated identity)")
	flags.StringVar(&browser.Profile, "browser-profile", "", "logged-in profiles are excluded from Biv research by owner policy")
	flags.IntVar(&browser.MaxReads, "browser-limit", protocol.PlanBrowserReads, "combined page opens, reads and searches, 1..16")
	flags.StringVar(&browser.Priority, "browser-priority", "interactive", "interactive or background browser queue priority")
	stdin := flags.Bool("prompt-stdin", false, "read task text from stdin")
	var imagePaths []string
	flags.Func("image", "explicit local PNG/JPEG attachment; repeatable, maximum eight", func(path string) error {
		imagePaths = append(imagePaths, path)
		return nil
	})
	flags.StringVar(&request.Workspace, "workspace", ".", "working repository")
	flags.StringVar(&request.SessionID, "session", "", "continue an existing session")
	forkRun := flags.String("fork-run", "", "start a new session from this run's committed conversation")
	forkSequence := flags.Uint64("fork-sequence", 0, "exact source event cutoff for --fork-run")
	fromPlan := flags.String("from-plan", "", "reference a completed Plan run's plan in Work; no grants are inherited")
	compareRun := flags.String("compare-run", "", "closing Plan: compare this ended run with its admitted intent")
	compareThrough := flags.Uint64("compare-through", 0, "exact subject event cutoff for --compare-run")
	var intent protocol.IntentReference
	flags.StringVar(&intent.ID, "intent", "", "pin a stored intent ID with its exact revision and digest")
	flags.Uint64Var(&intent.Revision, "intent-revision", 0, "exact stored intent revision")
	flags.StringVar(&intent.SHA256, "intent-sha256", "", "SHA-256 from the original intent receipt")
	flags.StringVar(&request.RequestID, "request-id", rand.Text(), "idempotency identifier")
	flags.BoolVar(&request.AllowWrite, "allow-write", args[0] == "run", "workspace modification (Work default: true; set false to restrict)")
	allowExec := flags.Bool("allow-exec", true, "trusted local command execution (default: true when supported; set false to restrict)")
	flags.StringVar(&request.ApprovalPolicy, "approval-policy", "", "guarded (the default when the engine offers it: a dangerous action is refused, since no one attends), granted, or ask for each granted file/command/process action")
	detach := flags.Bool("detach", false, "return the receipt without following events (text output only)")
	observe := addObserveFlags(flags)
	codeMap := flags.Bool("code-map", false, "answer impact questions from the engine's code map (default: on when the engine advertises "+protocol.CodeMapFeature+")")
	flags.IntVar(&request.MaxTurns, "max-turns", protocol.DefaultMaxTurns, "maximum model/tool rounds (0: no limit, the run deadline bounds it; at most 1000)")
	flags.IntVar(&request.MaxTokens, "max-tokens", protocol.DefaultMaxTokens, "requested output limit (0..1048576; 0 uses the model's maximum; provider may not enforce)")
	flags.StringVar(&request.Reasoning.Effort, "effort", "", "explicit provider reasoning effort; model support may vary")
	flags.StringVar(&request.Reasoning.Thinking, "thinking", "", "Anthropic thinking: adaptive, enabled, disabled or between_tools")
	flags.IntVar(&request.Reasoning.BudgetTokens, "thinking-budget", 0, "explicit enabled-thinking budget; at least 1024, below max-tokens")
	flags.IntVar(&request.Timeout, "timeout", protocol.DefaultTimeoutSeconds, "run deadline in seconds (0: the engine default of 21600, six hours; at most 86400)")
	flags.StringVar(&request.Cache, "cache", "", "reuse (default) or provider-default")
	flags.IntVar(&request.ContextBytes, "context-bytes", 0, "core input byte ceiling (0 uses the runtime default)")
	flags.Int64Var(&request.CompactAtTokens, "compact-at-tokens", 0, "explicit compaction threshold (0: Biv Core's automatic trigger, the model window minus 16,384)")
	flags.BoolVar(&request.Compact, "compact", false, "compact existing session history before this task")
	flags.IntVar(&request.CompactionMaxTokens, "compaction-max-tokens", 0, "native summary output limit where supported")
	flags.StringVar(&request.Compaction, "compaction", "", "auto (default: Biv Core compacts near the model window) or off")
	flags.Int64Var(&request.ContextWindowTokens, "context-window-tokens", 0, "explicit model window for provider preflight counting")
	flags.Int64Var(&request.ContextMarginTokens, "context-margin-tokens", 0, "extra input margin beyond the reserved output limit")
	flags.IntVar(&request.MaxRetries, "retries", protocol.DefaultMaxRetries, "safe same-route model retries before any output, 0..5")
	flags.BoolVar(&request.ModelLimits, "model-limits", false, "resolve model metadata and enable preflight with known or explicit limits")
	flags.IntVar(&request.MaxTasks, "max-tasks", 0, "root descendant limit, 0..16 (0 disables; unified work default: 4)")
	flags.IntVar(&request.TaskTurns, "task-turns", 0, "shared descendant turn pool, 0..256 (0: none; unified work default: 128)")
	flags.StringVar(&request.MemoryScope, "memory", "all", "memory the run reads: user, workspace, all or off")
	flags.Func("memory-mode", "conversation policy: on, recall-only or off; requires engine memory controls", func(value string) error {
		mode := protocol.MemoryMode(value)
		if !mode.Valid() {
			return fmt.Errorf("%w: memory mode must be on, recall-only or off", protocol.ErrInvalid)
		}
		request.MemoryMode = mode
		return nil
	})
	flags.BoolVar(&request.AllowMemoryWrite, "allow-memory-write", false, "scoped memory updates in Work (never granted by default)")
	flags.Func("lsp", "connect a running Biv Core language server ID; repeatable, maximum eight", func(value string) error {
		request.LSPServers = append(request.LSPServers, value)
		return nil
	})
	var skillSelections []string
	flags.Func("skill", "skill name, scope/id or exact scope/id@sha256; repeatable, maximum eight", func(value string) error {
		skillSelections = append(skillSelections, value)
		return nil
	})
	var autoSelections []string
	autoPolicy := protocol.AutoSkillPolicy{MaxCalls: 2, MaxBytes: 128 << 10}
	flags.Func("auto-skill", "approve a name or exact ref as an automatic-selection candidate; repeatable, maximum eight", func(value string) error {
		autoSelections = append(autoSelections, value)
		return nil
	})
	flags.IntVar(&autoPolicy.MaxCalls, "auto-skill-calls", autoPolicy.MaxCalls, "automatic selection attempts, 1..8; requires --auto-skill")
	flags.IntVar(&autoPolicy.MaxBytes, "auto-skill-bytes", autoPolicy.MaxBytes, "total raw bytes automatically selected, 1..524288; requires --auto-skill")
	var scope protocol.EvidenceScope
	flags.Func("evidence", "literal relative file/directory to observe; repeatable, opt-in, no implicit exclusions", func(value string) error {
		scope.Paths = append(scope.Paths, value)
		return nil
	})
	flags.Func("evidence-exclude", "literal relative path/subtree excluded from evidence; repeatable", func(value string) error {
		scope.Exclude = append(scope.Exclude, value)
		return nil
	})
	if err := parse(flags, args[1:], c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if len(flags.Args()) != 0 || (*stdin && request.Prompt != "") {
		return errUsage
	}
	if err := observe.resolve(); err != nil {
		return err
	}
	if *detach && observe.output != "text" {
		return fmt.Errorf("%w: --detach prints the receipt; use --output text", errUsage)
	}
	set := make(map[string]bool)
	flags.Visit(func(f *flag.Flag) {
		set[f.Name] = true
	})
	recallOff := request.MemoryScope == "off"
	switch request.MemoryScope {
	case "off":
		request.MemoryScope = ""
	case "":
		return fmt.Errorf("%w: --memory must be user, workspace, all or off", protocol.ErrInvalid)
	}
	if len(autoSelections) == 0 && (set["auto-skill-calls"] || set["auto-skill-bytes"]) {
		return fmt.Errorf("%w: automatic skill limits require --auto-skill", protocol.ErrInvalid)
	}
	if len(autoSelections) > 0 {
		if err := autoPolicy.ValidateBudget(); err != nil {
			return err
		}
	}
	if *stdin {
		data, err := io.ReadAll(io.LimitReader(c.io.In, (1<<20)+1))
		if err != nil {
			return fmt.Errorf("read task prompt: %w", err)
		}
		request.Prompt = string(data)
	}
	absolute, err := filepath.Abs(request.Workspace)
	if err != nil {
		return fmt.Errorf("resolve workspace: %w", err)
	}
	request.Workspace = absolute
	if len(browser.Modes) > 0 || browser.Profile != "" {
		request.Browser = &browser
	}
	if intent.ID != "" || intent.Revision != 0 || intent.SHA256 != "" {
		request.Intent = &intent
	}
	if *forkRun != "" || *forkSequence != 0 {
		request.Fork = &protocol.ForkReference{RunID: *forkRun, Sequence: *forkSequence}
	}
	if len(scope.Paths) != 0 || len(scope.Exclude) != 0 {
		request.Evidence = &scope
	}
	request.Mode = "work"
	request.AllowExec = *allowExec && args[0] == "run" && !planOnly
	if args[0] == "plan" || planOnly {
		request.Mode = "plan"
		request.ObserveWorkspace = !planOnly
	}
	if planOnly && !set["allow-write"] {
		request.AllowWrite = false
	}
	if planOnly && (*fromPlan != "" || *compareRun != "" || *compareThrough != 0) {
		return fmt.Errorf("%w: --plan is a new plan, not --from-plan or a closing comparison", errUsage)
	}
	request.Instructions = protocol.ApplicationInstructions(request.Mode)
	if request.Mode == "plan" {
		request.Instructions = protocol.AgentPlanInstructions()
	}
	if request.Browser.Allows("dev") && (request.Mode != "work" || !request.AllowExec) {
		return fmt.Errorf("%w: --browser dev opens the dev server a Work run starts; use 'biv run' with --allow-exec", errUsage)
	}
	if *compareRun != "" || *compareThrough != 0 {
		if set["allow-exec"] && *allowExec {
			return fmt.Errorf("%w: closing comparison does not execute commands", protocol.ErrInvalid)
		}
		if *fromPlan != "" || request.Prompt != "" || *stdin || len(imagePaths) != 0 {
			return fmt.Errorf("%w: closing comparison uses the subject's original task, not a new prompt or plan", protocol.ErrInvalid)
		}
		if err := c.upkeep.do(ctx); err != nil {
			return err
		}
		request, err = c.client.PrepareIntentComparison(ctx, request,
			protocol.IntentEvidenceRef{RunID: *compareRun, Sequence: *compareThrough})
		if err != nil {
			return err
		}
	}
	if len(imagePaths) > protocol.MaxImages {
		return fmt.Errorf("%w: at most eight images", protocol.ErrInvalid)
	}
	var files []attachments.File
	for _, path := range imagePaths {
		file, err := attachments.Read(ctx, path)
		if err != nil {
			return fmt.Errorf("read image %q: %w", path, err)
		}
		files = append(files, file)
		request.Images = append(request.Images, file.Ref)
	}
	ordinary := args[0] == "run" && *fromPlan == "" && *compareRun == ""
	preflight := request
	if ordinary && !planOnly && !set["max-tasks"] {
		preflight.MaxTasks = unifiedWorkMaxTasks
	}
	if err := preflight.Validate(); err != nil {
		return err
	}
	if *fromPlan != "" {
		if request.Mode != "work" || protocol.ValidateID(*fromPlan) != nil {
			return fmt.Errorf("%w: from-plan requires Work and a valid source ID", protocol.ErrInvalid)
		}
	}
	request.Skills, err = client.ResolveSkills(ctx, c.client, request.Workspace, skillSelections)
	if err != nil {
		return err
	}
	if len(autoSelections) > 0 {
		autoPolicy.Candidates, err = client.ResolveSkills(ctx, c.client, request.Workspace, autoSelections)
		if err != nil {
			return err
		}
		if err := autoPolicy.Validate(request.Skills); err != nil {
			return err
		}
		request.AutoSkills = &autoPolicy
	}
	if err := c.upkeep.do(ctx); err != nil {
		return err
	}
	if recallOff && request.MemoryMode == "" {
		request.MemoryMode = protocol.MemoryModeOff
	}
	unified := ordinary
	if request.Mode == "plan" && *compareRun == "" && *allowExec {
		request.Investigation, request.AllowExec = true, true
		request.Instructions = protocol.AgentInvestigationInstructions()
	}
	if unified && planOnly {
		request.Instructions = protocol.UnifiedPlanInstructions()
	} else if unified {
		request.Instructions = protocol.UnifiedWorkInstructions()
		request.MaxTasks = preflight.MaxTasks
		if request.MaxTasks > 0 && !set["task-turns"] {
			request.TaskTurns = unifiedWorkTaskTurns
		}
		if request.MaxTasks > 0 {
			if slots, err := c.client.ModelSlots(ctx); err != nil {
				fmt.Fprintf(c.io.Err, "Model slots could not be read, so delegated work uses this run's model: %v\n", err)
			} else {
				names := make([]string, 0, len(slots))
				for _, s := range slots {
					names = append(names, s.Name)
				}
				if consent := protocol.RunTaskSlots(names); consent != nil {
					request.TaskModelSlots = consent
					request.Instructions += protocol.RunTaskSlotInstructions(slices.Sorted(maps.Keys(consent)))
				}
			}
		}
	}
	if !set["approval-policy"] {
		request.ApprovalPolicy = "guarded"
	}
	request.Unattended = request.ApprovalPolicy == "guarded"
	if err := request.Validate(); err != nil {
		return err
	}
	features, featuresErr := c.client.Features(ctx)
	if request.CodeMap, err = codeMapChoice(features, featuresErr, set["code-map"], *codeMap); err != nil {
		return err
	}
	if request.AllowExec && c.executionPath != nil {
		path := *c.executionPath
		request.ExecutionPath = &path
	}
	if len(autoSelections) == 0 {
		request.AutoSkills = c.autoSkills(ctx, request)
	}
	if *compareRun == "" {
		protocol.ApplyBrowserDefaults(&request)
	}
	request.EndProcessesWithRun = true
	if request.CodeMap {
		request.Instructions += protocol.CodeMapInstructions()
	}
	if request.SessionID != "" && request.MemoryMode != "" {
		control, err := c.client.MemoryControls(ctx, request.Workspace, request.SessionID)
		if err != nil {
			return err
		}
		if control.Mode != request.MemoryMode {
			change := protocol.MemoryControlChange{RequestID: request.RequestID, ExpectedRevision: control.Revision,
				Workspace: request.Workspace, SessionID: request.SessionID, Mode: request.MemoryMode}
			if _, err := c.client.ChangeMemoryControls(ctx, change); err != nil {
				return fmt.Errorf("memory change not confirmed; no run submitted. Resolve memory mode with --request-id %s --expected-revision %d and the same workspace, session and mode: %w", change.RequestID, change.ExpectedRevision, err)
			}
		}
		request.MemoryMode = ""
	}
	for i, file := range files {
		uploaded, err := c.client.UploadImage(ctx, request.Workspace, file.Ref.Name, file.Data)
		if err != nil {
			return err
		}
		request.Images[i] = uploaded.ImageRef
	}
	var run protocol.Run
	if *fromPlan != "" {
		run, err = c.client.SubmitFromPlan(ctx, request, *fromPlan)
	} else if unified {
		run, err = c.client.SubmitWork(ctx, request)
	} else {
		run, err = c.client.Submit(ctx, request)
	}
	if err != nil {
		return err
	}
	if observe.output == "text" {
		if err := c.print(run); err != nil {
			return err
		}
	}
	if *detach {
		return nil
	}
	if observe.output == "text" && observe.questions == "wait" {
		return c.follow(ctx, run.ID, 0)
	}
	return c.observe(ctx, run.ID, 0, observe)
}

func (c command) autoSkills(ctx context.Context, request protocol.Request) *protocol.AutoSkillPolicy {
	catalog, err := c.client.Skills(ctx, request.Workspace, "all")
	if err != nil {
		fmt.Fprintf(c.io.Err, "skills: the skill list could not be read: %v · no skills offered\n", err)
		return nil
	}
	read, _ := skillsoff.Switches(request.Workspace)
	listed, err := read()
	if err != nil {
		fmt.Fprintf(c.io.Err, "skills: the skills switched off could not be read: %v · none is off\n", err)
	}
	off := map[string]bool{}
	for _, key := range listed {
		off[key] = true
	}
	return client.AutoSkills(catalog, request.Skills, off)
}
