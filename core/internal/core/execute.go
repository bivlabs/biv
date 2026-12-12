package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

var (
	ErrTurnLimit    = errors.New("model/tool turn limit reached")
	ErrContextLimit = errors.New("context budget exceeded")
)

func (e *Engine) execute(ctx context.Context, j *journal) {
	run, _ := j.state()
	save, err := startRunSave(ctx, e, j, run)
	if err == nil {
		if run.Request.Goal != nil && run.Request.Goal.Purpose == goalCheckPurpose {
			err = e.runChecks(ctx, j)
		} else {
			err = e.loop(ctx, j, save)
		}
	}
	if save == nil {
		err = errors.Join(err, j.finishSkillSelection())
	}
	run, _ = j.state()
	if backend, _ := e.routes.Backend(ctx, run.Request.Provider, run.Request.Auth); backend != nil {
		if ender, ok := backend.(provider.RunEnder); ok {
			ender.EndRun(string(run.ID))
		}
	}
	if err = settleTreeLimit(ctx, e, run, err); err != nil {
		e.Processes.CancelRun(string(run.ID))
		if save == nil {
			e.cancelChildren(run.ID)
		}
	} else if endsProcesses(run) {
		e.Processes.EndRun(string(run.ID))
	}
	if save != nil {
		err = errors.Join(err, save.finish(ctx, e, j, run))
		if err == nil && save.settling {
			e.mu.Lock()
			var settled bool
			settled, err = settleAndLearnLocked(ctx, e, j, save.audit, save.verdict)
			e.mu.Unlock()
			if settled || err == nil {
				return
			}
		}
		err = errors.Join(err, j.finishSkillSelection())
	}
	if run.State != Running {
		return
	}
	classifyRunEnd(ctx, e, j, &run, err)
	if persistErr := j.append(Event{Kind: "state", Run: &run}); persistErr != nil {
		return
	}
}

func endsProcesses(run Run) bool {
	return run.Request.EndProcessesWithRun || run.Request.Goal != nil || run.ParentRunID != ""
}

func (e *Engine) loop(ctx context.Context, j *journal, save *turnSave) (resultErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	run, _ := j.state()
	if err := e.captureBaseline(ctx, j, run); err != nil {
		return err
	}
	request, window, err := e.modelLimits(ctx, j, run.Request)
	if err != nil {
		return err
	}
	if window.Tokens > 0 {
		if err := j.append(Event{Kind: "model_window", ModelWindow: &window}); err != nil {
			return err
		}
	}
	backend, err := e.routes.Backend(ctx, request.Provider, request.Auth)
	if err != nil {
		return err
	}
	if backend == nil {
		return fmt.Errorf("%w: provider backend unavailable", ErrInvalid)
	}
	var resultCap int
	if limiter, ok := backend.(provider.ToolResultLimiter); ok {
		resultCap = limiter.MaxToolResultBytes()
	}
	e.mu.Lock()
	events, err := historyEventsLocked(e.runs, &e.recovery, run)
	e.mu.Unlock()
	if err != nil {
		return err
	}
	state, err := replayHistory(events, false)
	if err != nil {
		return err
	}
	if err := rebaseRoute(j, run, events, &state, e.Quota, e.now); err != nil {
		return err
	}
	if err := startHooks(ctx, j, run, events, &state); err != nil {
		return err
	}
	state.compaction = newCompactionPolicy(request, backend, window.Tokens)
	results, err := e.adoptTasks(j)
	if err != nil {
		return err
	}
	state.messages = append(state.messages, results...)
	state.cut = len(state.messages)
	shell, err := e.shellResults(j, request)
	if err != nil {
		return err
	}
	state.messages = append(state.messages, shell...)
	if blocked, err := initialPromptHook(ctx, j, &state, request.Prompt); blocked || err != nil {
		return err
	}
	message := provider.Message{Role: provider.User, Content: request.Prompt, Images: request.Images}
	prompt := Event{Kind: "message", Message: &message, PlanReading: startPlanReading(ctx, e, request)}
	if run.ParentRunID == "" && request.Goal == nil {
		prompt.Owner = ownerMark(request.Prompt, request.OwnerInput)
	}
	if err := j.append(prompt); err != nil {
		return err
	}
	if request.Loop.Version == 1 && e.config.Helper != nil && !request.unattended() && run.ParentRunID == "" && request.Goal == nil && request.MemoryExtraction == nil {
		_, admission, err := e.Event(run.ID, 1)
		if err != nil {
			return err
		}
		if prompt.Owner != nil || admission.Mutation != nil {
			if err := e.computer.UserMessage(e.config.Directory, string(run.SessionID)); err != nil {
				return err
			}
		}
	}
	state.messages = append(state.messages, message)
	runtime, executor := e.runExecutor(ctx, j, run, request)
	ctx, system, err := runInstructions(ctx, request)
	if err != nil {
		return err
	}
	system, err = projectIntent(j, request, system)
	if err != nil {
		return err
	}
	system = requestPolicy(system, request)
	system = workspaceContext(ctx, request.Workspace, system, e.now())
	system, err = projectWorkspaceEntry(j, system)
	if err != nil {
		return err
	}
	system, err = e.projectReadReuse(ctx, j, request, system)
	if err != nil {
		return err
	}
	system, err = e.projectSourceContext(request, system)
	if err != nil {
		return err
	}
	system, err = e.projectWorkResumeContext(ctx, run, system)
	if err != nil {
		return err
	}
	system, err = e.projectBrowserCapability(ctx, j, &executor, system)
	if err != nil {
		return err
	}
	system, err = e.projectSkills(ctx, j, request, system)
	if err != nil {
		return err
	}
	system, err = e.prepareSkillSelection(ctx, j, request, system)
	if err != nil {
		return err
	}
	system, err = e.projectLSP(j, request, system)
	if err != nil {
		return err
	}
	recall, err := e.recallMemory(ctx, j, run, request)
	if err != nil {
		return err
	}
	previousRun, err := e.projectPreviousRun(run, "")
	if err != nil {
		return err
	}
	beforeMemory := system
	frame := &memoryFrame{before: beforeMemory, after: previousRun, recall: &recall, state: &state}
	ctx = context.WithValue(ctx, memoryFrameKey{}, frame)
	system = beforeMemory + recall.text() + previousRun
	bound, err := runtime.bindOffer(ctx, executor, j, &state)
	if err != nil {
		return err
	}
	if bound.computer != nil {
		defer func() {
			if err := bound.computer.End(ctx); err != nil {
				resultErr = errors.Join(resultErr, err)
			}
		}()
	}
	offered := bound.Definitions()
	reflection := request.MemoryExtraction != nil || request.Goal != nil && request.Goal.Purpose == memoryReflectionPurpose
	if reflection {
		offered = nil
	}
	search := newHostedSearch(request, backend, reflection)
	definitions := search.tools(offered)
	toolJSON, err := json.Marshal(definitions)
	if err != nil {
		return fmt.Errorf("assemble tool definitions: %w", err)
	}
	systemHash := fmt.Sprintf("%x", sha256.Sum256([]byte(system)))
	toolsHash := fmt.Sprintf("%x", sha256.Sum256(toolJSON))
	cache := request.Cache
	if cache == "" {
		cache = provider.CacheReuse
	}
	cacheKey, err := cacheAffinity(run, toolsHash)
	if err != nil {
		return err
	}
	var previousMessages []byte
	stateDropped := false
	resetCommon := func() error {
		if ender, ok := backend.(provider.RunEnder); ok {
			ender.EndRun(string(run.ID))
		}
		if err := refreshGenerationState(j, events, &state, frame.preferences); err != nil {
			return err
		}
		frame.commonReset = true
		return nil
	}
	compactions := state.compactions
	refreshBundle := func(input *provider.Input, index int) error {
		if recall == nil || state.compactions == compactions {
			return nil
		}
		compactions = state.compactions
		if recall.bundle, err = e.refreshBundle(ctx, j, run, request); err != nil {
			return err
		}
		if err := recall.deduplicateSelf(j); err != nil {
			return err
		}
		gate, err := e.memoryGate(ctx, j, run, request, "after_compaction", nil)
		if err != nil {
			return err
		}
		if gate != nil {
			state.messages = append(state.messages, *gate)
		}
		system = beforeMemory + recall.text() + previousRun
		systemHash, input.System = fmt.Sprintf("%x", sha256.Sum256([]byte(system))), system
		if index == 0 {
			return nil
		}
		prefix := memoryPrefix(system, definitions, len(beforeMemory), len(system)-len(previousRun), run.ID)
		if err := j.append(Event{Kind: "context_prefix", Prefix: prefix}); err != nil {
			return err
		}
		state.prefix = prefix
		return nil
	}
	detour := detourRun(request)
	restated := make(map[string]bool)
	for index := 0; request.MaxTurns == 0 || index < request.MaxTurns; index++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		results, err := e.adoptTasks(j)
		if err != nil {
			return err
		}
		state.messages = append(state.messages, results...)
		if detour {
			ended, err := e.adoptedGraphs(j, run)
			if err != nil {
				return err
			}
			if err := e.detourReturn(ctx, j, run, request, &state, restated, ended); err != nil {
				return err
			}
		}
		pending, err := j.applyInstructions(ctx)
		if err != nil {
			return err
		}
		state.messages = append(state.messages, pending...)
		notices, err := e.noticeProcesses(j, run)
		if err != nil {
			return err
		}
		state.messages = append(state.messages, notices...)
		input := provider.Input{Model: request.Model, System: system,
			Tools: definitions, MaxTokens: request.MaxTokens, Reasoning: request.Reasoning, Cache: cache, CacheKey: cacheKey, RunID: string(run.ID),
			WebSearch: search.loopInput(j), ImageGeneration: runtime.imageGeneration(ctx, backend, executor)}
		input.WorkDisposition = request.WorkDisposition.Version == 1 &&
			!(request.Provider == provider.Anthropic && request.Auth == provider.OAuth)
		var refs []images.Ref
		for _, message := range state.messages {
			refs = append(refs, message.Images...)
		}
		input.ImageData, err = e.resolveImages(ctx, refs)
		if err != nil {
			return err
		}
		for {
			input, err = e.memoryModelInput(ctx, j, input, memoryInputPrepare, nil)
			if !errors.Is(err, errCommonMemoryChanged) {
				break
			}
			if err := resetCommon(); err != nil {
				return err
			}
		}
		if err != nil {
			return err
		}
		if err := e.prepareContext(ctx, j, request, backend, input, &state, index+1); err != nil {
			return err
		}
		if err := refreshBundle(&input, index); err != nil {
			return err
		}
		if index == 0 {
			prefix := memoryPrefix(system, definitions, len(beforeMemory), len(system)-len(previousRun), run.ID)
			if err := j.append(Event{Kind: "context_prefix", Prefix: prefix}); err != nil {
				return err
			}
			state.prefix = prefix
		}
		if err := debitRound(ctx, run.ID, index+1); err != nil {
			return err
		}
		var turn modelTurn
		overflowCompacted := false
		for {
			encoded, err := json.Marshal(state.messages)
			if err != nil {
				return fmt.Errorf("assemble model context: %w", err)
			}
			input.Messages = state.messages
			observation := ModelRequest{Turn: index + 1, Cache: cache, Reasoning: request.Reasoning,
				SystemSHA256: systemHash, ToolsSHA256: toolsHash, SystemBytes: len(system),
				ToolsJSONBytes: len(toolJSON), MessagesJSONBytes: len(encoded), MessageCount: len(state.messages),
				WebSearch: input.WebSearch != nil, ImageGeneration: input.ImageGeneration}
			observation = observation.withMessages(encoded, previousMessages, cacheKey)
			previousMessages = encoded
			turn, err = e.generate(ctx, j, input, observation, !stateDropped && holdsProviderState(state.messages))
			if err == nil {
				break
			}
			if errors.Is(err, errCommonMemoryChanged) {
				if err := resetCommon(); err != nil {
					return err
				}
				input, err = e.memoryModelInput(ctx, j, input, memoryInputPrepare, nil)
				if err != nil {
					return err
				}
				if err := e.prepareContext(ctx, j, request, backend, input, &state, index+1); err != nil {
					return err
				}
				if err := refreshBundle(&input, index+1); err != nil {
					return err
				}
				continue
			}
			if errors.Is(err, errContextOverflow) {
				if overflowCompacted || !compactionEnabled(request, state.compaction) {
					return errors.Join(fmt.Errorf("%w: the model's context window was exceeded", ErrContextLimit), err)
				}
				overflowCompacted = true
				state.force = "context_overflow"
				if err := e.prepareContext(ctx, j, request, backend, input, &state, index+1); err != nil {
					return err
				}
				if err := refreshBundle(&input, index+1); err != nil {
					return err
				}
				continue
			}
			if !errors.Is(err, errProviderStateRejected) {
				return fmt.Errorf("model turn: %w", err)
			}
			stateDropped = true
			if err := dropProviderState(j, events, &state, "provider_state_rejected"); err != nil {
				return err
			}
			if err := e.prepareContext(ctx, j, request, backend, input, &state, index+1); err != nil {
				return err
			}
			if err := refreshBundle(&input, index+1); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		cut := len(state.messages)
		if err := j.append(Event{Kind: "usage", Usage: &turn.Usage}); err != nil {
			return err
		}
		status, err := e.recordQuota(request, turn.Quota, "response")
		if request.Loop.Version == 1 && request.Auth == provider.OAuth {
			j.mu.Lock()
			j.lastPlan = nil
			if len(status.Windows) > 0 {
				j.lastPlan = reading(status)
			}
			j.mu.Unlock()
		}
		if err != nil {
			return err
		}
		hosted, image, err := runtime.recordHosted(ctx, executor, turn.Hosted)
		if err != nil {
			return err
		}
		turn.ToolCalls = slices.Clone(turn.ToolCalls)
		for i, call := range turn.ToolCalls {
			turn.ToolCalls[i] = call.WithSafeArguments()
		}
		assistant := provider.Message{Role: provider.Assistant, Content: turn.Text, ToolCalls: turn.ToolCalls, Native: turn.Native}
		if maskRun(request) {
			maskBrowserMessage(&assistant, runtime.maskedPage(), j.hooks != nil)
		}
		j.mu.Lock()
		finalEvent, err := j.appendLocked(Event{Kind: "message", Message: &assistant, ReplyWords: turn.words})
		j.mu.Unlock()
		if err != nil {
			return err
		}
		state.cut = cut
		state.messages = append(append(state.messages, hosted...), assistant)
		state.tokens = reportedTokens(turn.Usage)
		state.reportedLen = len(state.messages)
		endBrowserChecks(e.Browser, run, turn.ToolCalls)
		if search.record(turn.Hosted) {
			definitions = offered
			if toolJSON, err = json.Marshal(definitions); err != nil {
				return fmt.Errorf("assemble tool definitions: %w", err)
			}
			toolsHash = fmt.Sprintf("%x", sha256.Sum256(toolJSON))
			prefix := memoryPrefix(system, definitions, len(beforeMemory), len(system)-len(previousRun), run.ID)
			if err := j.append(Event{Kind: "context_prefix", Prefix: prefix}); err != nil {
				return err
			}
			state.prefix = prefix
		}
		if reflection {
			if len(turn.ToolCalls) != 0 {
				return fmt.Errorf("%w: memory reflection cannot invoke tools", ErrInvalid)
			}
			return nil
		}
		if len(turn.ToolCalls) == 0 && !image {
			final := workFinal{event: finalEvent}
			if input.WorkDisposition && len(turn.Hosted) == 0 {
				final.candidate = turn.WorkDisposition
			}
			settled, err := e.finishTurn(ctx, j, &state, final, save, index+1 == request.MaxTurns)
			if err != nil || settled {
				return err
			}
			continue
		}
		var ended []GraphView
		first := len(state.messages)
		for i, call := range turn.ToolCalls {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := j.append(Event{Kind: "tool_started", ToolCall: &assistant.ToolCalls[i]}); err != nil {
				return err
			}
			output, toolErr := bound.invoke(ctx, call, &turn)
			call = output.Call
			result, err := toolResultMessage(call.ID, output.ModelOutput(), toolErr)
			if err != nil {
				return err
			}
			result.ResultImages = runtime.takeResultImages(call.ID)
			if err := appendToolResultWithWords(ctx, j, call, &result); err != nil {
				return err
			}
			if errors.Is(toolErr, errAdmissionNoProgress) {
				return toolErr
			}
			state.messages = append(state.messages, result)
			if detour {
				view, err := e.reportedGraph(ctx, run, call, output.Output)
				if err != nil {
					return err
				}
				if view != nil {
					ended = append(ended, *view)
				}
			}
		}
		var turnResults []provider.Message
		for _, message := range state.messages[first:] {
			if message.Role == provider.ToolRole {
				turnResults = append(turnResults, message)
			}
		}
		fold, err := foldTurnResults(j, request, window.Tokens, resultCap, turn.ToolCalls, turnResults)
		if err != nil {
			return err
		}
		if fold != nil {
			state.messages = append([]provider.Message(nil), state.messages...)
			applyToolFold(state.messages, *fold)
		}
		if err := e.detourReturn(ctx, j, run, request, &state, restated, ended); err != nil {
			return err
		}
	}
	return ErrTurnLimit
}

func (j *journal) appendToolResult(call provider.ToolCall, result *provider.Message) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.flushLocked(); err != nil {
		return err
	}
	if call.Name == "read_file" && !result.IsError {
		var args tools.ReadArguments
		if json.Unmarshal(call.Arguments, &args) == nil && args.Ranged() {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal([]byte(result.Content), &fields); err != nil {
				return err
			}
			fields["result_sequence"] = json.RawMessage(fmt.Sprint(j.log.Count() + 1))
			data, err := json.Marshal(fields)
			if err != nil {
				return err
			}
			result.Content = string(data)
		}
	}
	event, err := j.appendLocked(Event{Kind: "message", Message: result})
	if err != nil {
		return err
	}
	return recordResearchLocked(j, call, event)
}
