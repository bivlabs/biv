package core

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/sessions"
)

type Route struct {
	Provider provider.Name     `json:"provider"`
	Auth     provider.AuthMode `json:"auth"`
	Model    string            `json:"model"`
}

type RouteChange struct {
	ResetsAt              *time.Time `json:"resets_at,omitempty"`
	From                  Route      `json:"from"`
	To                    Route      `json:"to"`
	AccountChanged        bool       `json:"account_changed,omitempty"`
	DroppedProviderState  int        `json:"dropped_provider_state,omitempty"`
	RestoredProviderState int        `json:"restored_provider_state,omitempty"`
	Reason                string     `json:"reason,omitempty"`
}

func routeChangeReason(r Request) string {
	switch {
	case r.RouteAsked:
		return "asked"
	case r.ModelChoice != nil && r.ModelChoice.Candidate == "fallback" &&
		(r.ModelChoice.Reason == "primary_low" || r.ModelChoice.Reason == "primary_stopped"):
		return "limit"
	}
	return ""
}

type historyRoute = sessions.RouteIdentity

func routeOf(request Request) historyRoute {
	return historyRoute{Provider: request.Provider, Auth: request.Auth, Model: request.Model, Binding: request.AuthBindingID}
}

func (state *contextState) owned(messages []provider.Message, request Request) {
	for _, message := range messages {
		if message.Native != nil {
			route := routeOf(request)
			state.nativeRoute = &route
			return
		}
	}
}

func (state *contextState) routeChanged() {
	state.prefix, state.tokens, state.compacted, state.nativeRoute = nil, nil, false, nil
}

func portableMessages(messages []provider.Message, own func(int) bool) (portable []provider.Message, dropped, restored int) {
	return sessions.PortableMessages(messages, own)
}

func (h historyRun) askedModel() bool {
	if h.journal == nil || h.run.Request.Import != nil {
		return true
	}
	h.journal.mu.Lock()
	defer h.journal.mu.Unlock()
	first := h.journal.index.firstModel
	return first != 0 && first <= h.through
}

func routedRequest(history []historyRun) (Request, bool) {
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].askedModel() {
			return history[i].run.Request, true
		}
	}
	return Request{}, false
}

func rebaseRoute(j *journal, run Run, history []historyRun, state *contextState, readings quota.Recorder, now func() time.Time) error {
	if len(history) == 0 {
		return nil
	}
	current := run.Request
	previous, routed := routedRequest(history)
	stale := state.nativeRoute != nil && *state.nativeRoute != routeOf(current)
	if !stale && (!routed || routeOf(previous) == routeOf(current) || previous.Import != nil) {
		return nil
	}
	if !routed {
		previous = history[len(history)-1].run.Request
	}
	change := RouteChange{From: Route{previous.Provider, previous.Auth, previous.Model}, To: Route{current.Provider, current.Auth, current.Model},
		AccountChanged: previous.Provider == current.Provider && previous.Auth == current.Auth &&
			previous.AuthBindingID != "" && previous.AuthBindingID != current.AuthBindingID, Reason: routeChangeReason(current)}
	event := Event{Kind: "context_route_changed", RouteChange: &change}
	if routed && current.Loop.Version == 1 && previous.Auth == provider.OAuth && current.Auth == provider.OAuth && previous.Provider != current.Provider {
		statuses, err := readings.Routing()
		if err == nil {
			at := now()
			w := quota.LimitingWindow(statuses, string(previous.Provider), string(previous.Auth), previous.AuthBindingID, previous.Model, at)
			if w != nil && w.ResetAt != nil && w.ResetAt.After(at) {
				change.ResetsAt = w.ResetAt
			}
		}
	}
	original, err := replayHistory(history, true)
	if err != nil {
		return err
	}
	here := routeOf(current)
	portable, dropped, restored := portableMessages(original.plain, func(i int) bool { return original.plainRoutes[i] == here })
	if stale || restored > 0 {
		source, err := json.Marshal(state.messages)
		if err != nil {
			return fmt.Errorf("encode route change source: %w", err)
		}
		after, err := json.Marshal(portable)
		if err != nil {
			return fmt.Errorf("encode portable context: %w", err)
		}
		change.DroppedProviderState, change.RestoredProviderState = dropped, restored
		event.Checkpoint = &ContextCheckpoint{SourceCount: len(state.messages),
			SourceSHA256: fmt.Sprintf("%x", sha256.Sum256(source)), Messages: portable,
			BeforeBytes: len(source), AfterBytes: len(after), Reason: "route_changed"}
	}
	if err := j.append(event); err != nil {
		return err
	}
	if event.Checkpoint != nil {
		if err := state.apply(*event.Checkpoint); err != nil {
			return err
		}
	}
	state.routeChanged()
	state.rebased = true
	if event.Checkpoint != nil {
		state.owned(portable, current)
	}
	return nil
}

func replayHistory(history []historyRun, plain bool) (contextState, error) {
	return replaySealing(history, plain, nil)
}

func replaySealing(history []historyRun, plain bool, reseal func(RunID, uint64, string)) (contextState, error) {
	var state contextState
	redacted := false
	for _, previous := range history {
		add := func(message provider.Message) {
			state.messages = append(state.messages, message)
			state.owned([]provider.Message{message}, previous.run.Request)
			state.plain = append(state.plain, message)
			state.plainRoutes = append(state.plainRoutes, routeOf(previous.run.Request))
		}
		pending := make(map[string]bool)
		var order []string
		applied := make(map[string]bool)
		var queued []Instruction
		err := previous.scan(func(event Event) error {
			state.outside.Observe(string(previous.run.SessionID), event.Kind, event.Text)
			redacted = redacted || event.Redaction != nil && len(event.Redaction.Fields) > 0
			if event.Kind == "input_sources" {
				return nil
			}
			if event.Checkpoint != nil {
				checkpoint := *event.Checkpoint
				if err := restoreMemoryReferences(event.Kind, previous.run.Request, state, &checkpoint, redacted); err != nil {
					return err
				}
				if digest, ok := state.sourceDigest(checkpoint.SourceCount); reseal != nil && redacted && ok && digest != checkpoint.SourceSHA256 {
					reseal(previous.run.ID, event.Sequence, digest)
					checkpoint.SourceSHA256 = digest
				}
				if err := state.apply(checkpoint); err != nil {
					return err
				}
				state.owned(event.Checkpoint.Messages, previous.run.Request)
			}
			if event.Kind == "context_route_changed" {
				state.routeChanged()
				if event.Checkpoint != nil {
					state.owned(event.Checkpoint.Messages, previous.run.Request)
				}
			}
			if event.Kind == "context_provider_state_dropped" {
				state.providerStateDropped()
			}
			if event.Prefix != nil {
				if err := event.Prefix.Memory.validate(event.Prefix.System); err != nil {
					return err
				}
				event.Prefix.ownerRun = previous.run.ID
				state.prefix = event.Prefix
			}
			if event.Kind == "model_request" && event.Purpose == "" && event.ModelRequest != nil {
				state.commonDigest, state.commonObserved = event.ModelRequest.CommonMemorySHA256, true
			}
			if event.Usage != nil && event.Purpose == "" {
				state.tokens = reportedTokens(*event.Usage)
				state.reportedLen = len(state.messages)
			}
			if event.Instruction != nil {
				if event.Kind == "instruction_applied" {
					applied[event.Instruction.RequestID] = true
				}
				if event.Kind == "instruction_queued" {
					queued = append(queued, *event.Instruction)
				}
			}
			if event.Withdrawal != nil {
				for _, steer := range event.Withdrawal.Steers {
					applied[steer.RequestID] = true
				}
			}
			if event.ToolFold != nil {
				applyToolFold(state.messages, *event.ToolFold)
				applyToolFold(state.plain, *event.ToolFold)
			}
			if event.Message == nil {
				return nil
			}
			message := *event.Message
			message.MemoryReference = event.Kind == "memory_gate" && event.Gate != nil
			add(message)
			for _, call := range message.ToolCalls {
				pending[call.ID] = true
				order = append(order, call.ID)
			}
			if message.Role == provider.ToolRole {
				delete(pending, message.ToolCallID)
			}
			return nil
		})
		if err != nil {
			return contextState{}, err
		}
		for _, id := range order {
			if pending[id] {
				content := "The core stopped without a durable result for this call. Its side effects are unknown. Inspect current state before proposing the operation again."
				if previous.forkCut {
					content = "The selected history boundary has no durable result for this call. Its side effects are unknown; the original run may still be active. Inspect current state before proposing the operation again."
				}
				add(provider.Message{Role: provider.ToolRole, ToolCallID: id, IsError: true, Content: content})
			}
		}
		for _, instruction := range queued {
			if !applied[instruction.RequestID] {
				add(provider.Message{Role: provider.User, Content: instruction.Text, Images: instruction.Images})
			}
		}
	}
	if !plain {
		state.plain, state.plainRoutes = nil, nil
	}
	return state, nil
}

type ForkReference = sessions.ForkReference

type historyRun struct {
	run     Run
	journal *journal
	through uint64
	forkCut bool
	events  []Event
}

func (h historyRun) scan(visit func(Event) error) error {
	if h.journal == nil {
		for _, event := range h.events {
			if err := visit(event); err != nil {
				return err
			}
		}
		return nil
	}
	h.journal.mu.Lock()
	defer h.journal.mu.Unlock()
	return h.journal.scanLocked(0, min(h.through, h.journal.log.Count()), visit)
}

func ownTurn(r runTools, run Run) bool {
	return run.ParentRunID == "" && run.Request.Workspace == r.run.Request.Workspace && !(r.run.Request.AgentClient && run.Request.ClientID != r.run.Request.ClientID)
}

func savedEvents(j *journal, kind string, through uint64) ([]Event, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var events []Event
	for _, seq := range j.index.selected[kind] {
		if seq > through {
			break
		}
		event, err := j.eventLocked(seq)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, nil
}

func historyEventsLocked(runs map[RunID]*activeRun, recovery *recoveryState, current Run) ([]historyRun, error) {
	if err := recovery.workspaceAvailable(current.Request.Workspace); err != nil {
		return nil, err
	}
	prior, origin, err := sessionHistoryLocked(runs, current)
	if err != nil {
		return nil, err
	}
	groups := [][]historyRun{prior}
	seen := map[SessionID]bool{current.SessionID: true}
	for depth := 0; origin.Fork != nil; depth++ {
		ref := origin.Fork
		if depth == 16 {
			return nil, fmt.Errorf("%w: fork ancestry exceeds 16 source chains", ErrInvalid)
		}
		if err := ref.Validate(); err != nil {
			return nil, err
		}
		active, ok := runs[ref.RunID]
		if !ok {
			if recovery.runs[ref.RunID] {
				return nil, ErrQuarantined
			}
			return nil, fmt.Errorf("%w: fork source run", ErrNotFound)
		}
		source, _ := active.journal.state()
		sourceValue := priorOf(source)
		if !sourceValue.TopLevel() {
			return nil, fmt.Errorf("%w: fork source must be a top-level run", ErrInvalid)
		}
		if source.SessionID == "" || seen[source.SessionID] {
			return nil, fmt.Errorf("%w: cyclic or invalid fork session", ErrInvalid)
		}
		seen[source.SessionID] = true
		if !origin.ForkFollows(sourceValue) {
			return nil, fmt.Errorf("%w: fork pins workspace, provider, auth mode and model", ErrConflict)
		}
		if ref.Sequence > sourceValue.Sequence {
			return nil, fmt.Errorf("%w: fork source event does not exist", ErrInvalid)
		}
		cut := ref.Sequence
		prior, origin, err = sessionHistoryLocked(runs, source)
		if err != nil {
			return nil, err
		}
		for _, previous := range prior {
			if !priorOf(previous.run).TopLevel() {
				return nil, fmt.Errorf("%w: fork source session contains a child run", ErrInvalid)
			}
		}
		groups = append(groups, append(prior, historyRun{run: source, journal: active.journal, through: cut, forkCut: true}))
	}
	var events []historyRun
	for i := len(groups) - 1; i >= 0; i-- {
		for _, previous := range groups[i] {
			events = append(events, previous)
		}
	}
	return events, nil
}

func (state *recoveryState) historyLookup(runs map[RunID]*activeRun) func(Run) ([]historyRun, error) {
	return func(run Run) ([]historyRun, error) { return historyEventsLocked(runs, state, run) }
}

func priorOf(run Run) sessions.Prior {
	req := run.Request
	return sessions.Prior{ID: run.ID, SessionID: run.SessionID, Index: run.SessionIndex,
		Parent: run.ParentRunID, Depth: run.Depth, Sequence: run.Sequence, Running: run.State == Running,
		Fork: req.Fork, Continued: req.SessionID != "", Workspace: req.Workspace, Route: routeOf(req),
		Imported: req.Import != nil, AllowRouteChange: req.AllowRouteChange}
}

func sessionHistoryLocked(runs map[RunID]*activeRun, current Run) ([]historyRun, sessions.Prior, error) {
	origin := priorOf(current)
	if err := origin.ValidateOrigin(); err != nil {
		return nil, sessions.Prior{}, err
	}
	var prior []historyRun
	for _, active := range runs {
		run, _ := active.journal.state()
		if priorOf(run).Precedes(origin) {
			prior = append(prior, historyRun{run: run, journal: active.journal, through: run.Sequence})
		}
	}
	sort.Slice(prior, func(i, j int) bool { return prior[i].run.SessionIndex < prior[j].run.SessionIndex })
	values := make([]sessions.Prior, len(prior))
	for i, previous := range prior {
		values[i] = priorOf(previous.run)
	}
	if err := origin.ValidatePrefix(values); err != nil {
		if err == sessions.ErrRouteMismatch || err == sessions.ErrActivePrior {
			err = fmt.Errorf("%w: %s", ErrConflict, err)
		}
		return nil, sessions.Prior{}, err
	}
	if len(values) > 0 {
		origin = values[0]
	}
	return prior, origin, nil
}
