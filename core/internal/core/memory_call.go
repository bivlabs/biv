package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
	"sort"
)

type memoryFrameKey struct{}

type memoryInputPurpose uint8

const (
	memoryInputPrepare memoryInputPurpose = iota
	memoryInputBudget
	memoryInputGenerate
	memoryInputCompact
)

var errCommonMemoryChanged = errors.New("common memory changed before generation admission")

type memoryFrame struct {
	before, after  string
	recall         **memoryRecall
	state          *contextState
	gated          bool
	previous       []byte
	preparedCommon string
	callCommon     string
	commonReset    bool
	retry          *generationRetry
	preferences    preferenceView
}

func (e *Engine) memoryMode(run Run) (memory.ControlMode, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return memoryModeLocked(e.runs, e.Memory, run)
}

func (e *Engine) memoryModelInput(ctx context.Context, j *journal, input provider.Input, purpose memoryInputPurpose, original *ContextPrefix) (provider.Input, error) {
	run, _ := j.state()
	frame, _ := ctx.Value(memoryFrameKey{}).(*memoryFrame)
	if frame != nil && purpose == memoryInputGenerate {
		if !frame.gated && run.Request.MemoryGate != nil {
			message, err := e.memoryGate(ctx, j, run, run.Request, run.Request.MemoryGate.Point, nil)
			if err != nil {
				return input, err
			}
			if message != nil {
				frame.state.messages = append(frame.state.messages, *message)
			}
			frame.gated = true
		}
		if err := e.ownerNoteMemoryGate(ctx, j, run, frame.state); err != nil {
			return input, err
		}
		input.Messages = frame.state.messages
	}
	mode, err := e.memoryMode(run)
	if err != nil {
		return input, err
	}
	if original == nil && frame != nil && mode != memory.MemoryOff && *frame.recall == nil && run.Request.MemoryScope != "" {
		recall, err := e.recallMemory(ctx, j, run, run.Request)
		if err != nil {
			return input, err
		}
		*frame.recall = recall
	}
	e.mu.Lock()
	err = e.admitMemoryExtractionLocked(ctx, run.Request)
	mode, modeErr := memoryModeLocked(e.runs, e.Memory, run)
	common, digest := "", ""
	var forgotten []string
	var prefs preferenceView
	if err == nil && modeErr == nil && run.Request.Loop.Version == 1 && run.Request.MemoryScope != "" {
		var snap memory.Snapshot
		snap, forgotten, err = forgottenTerms(e, run.Request)
		if err == nil {
			activeFrame := frame
			if mode == memory.MemoryOff {
				activeFrame = nil
			}
			prefs, err = preferenceInputLocked(ctx, e, j, run, activeFrame, snap)
		}
	}
	if err == nil && modeErr == nil && frame != nil && purpose != memoryInputCompact {
		common, digest, err = e.commonMemoryInputLocked(ctx, j, run, mode, frame)
		if prefs.generation != 0 && (mode != memory.MemoryOff || prefs.history.Revised()) {
			digest = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:pref:%d", digest, prefs.generation))))
		}
		if len(forgotten) > 0 {
			raw, _ := json.Marshal(forgotten)
			digest = fmt.Sprintf("%x", sha256.Sum256(append([]byte(digest), raw...)))
		}
	}
	e.mu.Unlock()
	if err != nil {
		return input, memoryLearningStop(j, err)
	}
	if modeErr != nil {
		return input, modeErr
	}
	historical := func(s string) string {
		return maskForgotten(prefs.history.Prose(s), forgotten)
	}
	if original != nil {
		input.System = original.System
		if mode == memory.MemoryOff || len(forgotten) > 0 || prefs.history.Revised() {
			input.System, err = e.memorylessPrefix(*original)
			if err != nil {
				return input, err
			}
			if span := original.Memory; span != nil && prefs.history.Revised() {
				input.System = original.System[:span.Start] + historical(original.System[span.End:])
			}
		}
	} else if frame != nil {
		input.System = frame.before + historical(frame.after)
		if mode != memory.MemoryOff {
			input.System = frame.before + maskForgotten((*frame.recall).text(), forgotten) + historical(frame.after)
		}
	}
	if frame != nil && purpose != memoryInputCompact {
		if (purpose == memoryInputPrepare || purpose == memoryInputGenerate) && !frame.commonReset &&
			frame.state.commonObserved && (frame.state.commonDigest == "" || frame.state.commonDigest != digest) {
			return input, errCommonMemoryChanged
		}
		switch purpose {
		case memoryInputBudget:
			input.System += maskForgotten(common, forgotten)
			frame.preparedCommon = digest
		case memoryInputGenerate:
			if frame.preparedCommon != digest {
				return input, errCommonMemoryChanged
			}
			input.System += maskForgotten(common, forgotten)
			frame.callCommon = digest
		}
	}
	if len(forgotten) > 0 || prefs.history.Revised() {
		input.Messages = replaySelectionEchoes(input.Messages, prefs.history)
		memoryCalls := make(map[string]bool)
		for i := range input.Messages {
			m := &input.Messages[i]
			originalContent := m.Content
			if m.Role == provider.ToolRole && memoryCalls[m.ToolCallID] && prefs.history.ObsoleteReceipt(m.Content) {
				m.Content = `{"superseded":true}`
			} else if m.Role == provider.ToolRole && !memoryCalls[m.ToolCallID] || m.Role == provider.User && m.Content == run.Request.Prompt && !m.MemoryReference {
				m.Content = maskForgotten(m.Content, forgotten)
			} else {
				m.Content = historical(m.Content)
			}
			if len(forgotten) > 0 || originalContent != m.Content {
				m.Native = nil
			}
			m.ToolCalls = slices.Clone(m.ToolCalls)
			for k := range m.ToolCalls {
				c := &m.ToolCalls[k]
				memoryCalls[c.ID] = strings.HasPrefix(c.Name, "memory_") || c.Name == "ask_user" || c.Name == "read_input"
				if maskForgotten(string(c.Arguments), forgotten) != string(c.Arguments) || memoryCalls[c.ID] && historical(string(c.Arguments)) != string(c.Arguments) {
					c.Arguments = json.RawMessage(`{}`)
					m.Native = nil
				}
			}
		}
	}
	if mode == memory.MemoryOff {
		messages := make([]provider.Message, 0, len(input.Messages))
		for _, message := range input.Messages {
			if !message.MemoryReference {
				messages = append(messages, message)
			}
		}
		input.Messages = messages
	}
	personalWriter := run.Attendance == p.Attended && run.Request.OwnerInput != nil && run.Request.AllowMemoryWrite
	if mode != memory.MemoryOn || personalWriter {
		tools := make([]provider.Tool, 0, len(input.Tools))
		for _, definition := range input.Tools {
			switch definition.Name {
			case "memory_update":
				if mode != memory.MemoryOn {
					continue
				}
				definition.Description = "Apply this turn’s explicitly typed preference instruction only. Save verbatim words from the prompt, correct the named preference at its current revision, or forget the named preference with retract. A preference uses a preference- ID. The runtime validates the original speaker and quote; do not supply metadata. Full erasure is not a tool."
			case "memory_search", "memory_get", "memory_source":
				if mode == memory.MemoryOff {
					continue
				}
			}
			tools = append(tools, definition)
		}
		input.Tools = tools
		encoded, err := json.Marshal(tools)
		if err != nil {
			return input, err
		}
		input.CacheKey, err = cacheAffinity(run, fmt.Sprintf("%x", sha256.Sum256(encoded)))
		if err != nil {
			return input, err
		}
	}
	if run.Request.MemoryExtraction != nil || run.Request.Goal != nil && run.Request.Goal.Purpose == memoryReflectionPurpose {
		input.Tools, input.WebSearch, input.ImageGeneration = nil, nil, false
		input.WorkDisposition = false
	}
	return input, nil
}

func memoryObservation(input provider.Input, observation ModelRequest) (ModelRequest, []byte, error) {
	messages, err := json.Marshal(input.Messages)
	if err != nil {
		return observation, nil, err
	}
	observation.SystemSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(input.System)))
	observation.SystemBytes = len(input.System)
	tools, err := json.Marshal(input.Tools)
	if err != nil {
		return observation, nil, err
	}
	observation.ToolsSHA256 = fmt.Sprintf("%x", sha256.Sum256(tools))
	observation.ToolsJSONBytes = len(tools)
	if observation.Cache != provider.CacheProviderDefault {
		observation.CacheKeySHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(input.CacheKey)))
	}
	observation.MessagesJSONBytes, observation.MessageCount = len(messages), len(input.Messages)
	actualHash := fmt.Sprintf("%x", sha256.Sum256(messages))
	if observation.MessagesSHA256 != actualHash {
		observation.MessagesSHA256 = actualHash
		observation.PreviousPrefixRetained = nil
		observation.CommonPrefixBytes = 0
	}
	return observation, messages, nil
}

type ContextMemorySpan struct {
	Start  int    `json:"start"`
	End    int    `json:"end"`
	SHA256 string `json:"sha256"`
}

func (span *ContextMemorySpan) validate(system string) error {
	if span == nil {
		return nil
	}
	if span.Start < 0 || span.End < span.Start || span.End > len(system) ||
		!utf8.ValidString(system[:span.Start]) || !utf8.ValidString(system[span.Start:span.End]) ||
		!utf8.ValidString(system[span.End:]) ||
		fmt.Sprintf("%x", sha256.Sum256([]byte(system[span.Start:span.End]))) != span.SHA256 {
		return fmt.Errorf("%w: invalid context memory span or digest", ErrInvalid)
	}
	return nil
}

func forgottenTerms(e *Engine, q Request) (memory.Snapshot, []string, error) {
	query, err := memoryProjectQuery(e, q, q.MemoryScope, "", false)
	if err != nil {
		return memory.Snapshot{}, nil, err
	}
	query.IncludeInactive, query.IncludeRetracted = true, true
	snap, err := e.Memory.Search(query)
	if err != nil {
		return snap, nil, err
	}
	set := map[string]bool{}
	add := func(s string) {
		if s != "" {
			set[s] = true
			b, _ := json.Marshal(s)
			set[string(b[1:len(b)-1])] = true
		}
	}
	for _, entry := range snap.Entries {
		if entry.Erased || entry.Metadata == nil || !entry.Metadata.Forgotten {
			continue
		}
		add(entry.ID)
		records, err := e.Memory.History(entry.Key)
		if err != nil {
			return snap, nil, err
		}
		for _, r := range records {
			add(r.Change.Content)
			if m := r.Change.Metadata; m != nil {
				add(m.Detail)
				for _, s := range m.Sources {
					add(s.Quote)
				}
			}
		}
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return snap, out, nil
}
func maskForgotten(text string, terms []string) string {
	for _, s := range terms {
		text = strings.ReplaceAll(text, s, string(memory.MaskRune))
	}
	return text
}

func memoryPrefix(system string, tools []provider.Tool, start, end int, owner RunID) *ContextPrefix {
	return &ContextPrefix{System: system, Tools: tools, ownerRun: owner,
		Memory: &ContextMemorySpan{Start: start, End: end,
			SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(system[start:end])))}}
}

func (e *Engine) memorylessPrefix(prefix ContextPrefix) (string, error) {
	if err := prefix.Memory.validate(prefix.System); err != nil {
		return "", err
	}
	if span := prefix.Memory; span != nil {
		return prefix.System[:span.Start] + prefix.System[span.End:], nil
	}
	e.mu.Lock()
	active := e.runs[prefix.ownerRun]
	if active == nil {
		e.mu.Unlock()
		return "", fmt.Errorf("%w: legacy prefix has no owning run", ErrInvalid)
	}
	run, _ := active.journal.state()
	e.mu.Unlock()
	if run.Request.MemoryScope == "" {
		return prefix.System, nil
	}
	system, err := projectIntent(active.journal, run.Request, "")
	if err != nil {
		return "", err
	}
	return requestPolicy(system, run.Request), nil
}

func resealMemoryPrefix(doc map[string]any, original *ContextPrefix, redaction *EventRedaction) {
	if original == nil || original.Memory == nil {
		return
	}
	prefix := doc["prefix"].(map[string]any)
	system := prefix["system"].(string)
	runes := []rune(system)
	start := len(string(runes[:utf8.RuneCountInString(original.System[:original.Memory.Start])]))
	end := len(string(runes[:utf8.RuneCountInString(original.System[:original.Memory.End])]))
	prefix["memory"] = &ContextMemorySpan{Start: start, End: end,
		SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(system[start:end])))}
	if !slices.Contains(redaction.Resealed, "/prefix/memory") {
		redaction.Resealed = append(redaction.Resealed, "/prefix/memory")
	}
}

func restoreMemoryReferences(kind string, request Request, state contextState, checkpoint *ContextCheckpoint, redacted bool) error {
	if kind != "context_route_changed" && kind != "context_provider_state_dropped" {
		return nil
	}
	here := routeOf(request)
	portable, _, _ := portableMessages(state.plain, func(i int) bool {
		return kind == "context_route_changed" && state.plainRoutes[i] == here
	})
	expected, err := json.Marshal(portable)
	if err != nil {
		return err
	}
	actual, err := recordedPortable(kind, checkpoint, expected)
	if err != nil {
		return err
	}
	if !bytes.Equal(expected, actual) {
		if !redacted || !sameRedactedJSON(expected, actual) {
			return fmt.Errorf("%w: portable checkpoint differs from its original messages", ErrConflict)
		}
		for i := range portable {
			checkpoint.Messages[i].MemoryReference = portable[i].MemoryReference
		}
		return nil
	}
	checkpoint.Messages = portable
	return nil
}

var PolicyGatePoints = []string{"detour_return", "scope_check", "intent_comparison"}

type RunMemoryGate struct {
	Point string `json:"point"`
}

func parseMemoryGate(request *Request) error {
	gate := request.MemoryGate
	if gate == nil {
		return nil
	}
	if gate.Point != "plan_agreement" && (request.Goal == nil || request.Goal.Purpose != "") ||
		request.Goal != nil && request.Goal.Purpose != "" {
		return fmt.Errorf("%w: memory_gate is set only by a goal's policy on the runs it submits", ErrInvalid)
	}
	if gate.Point != "plan_agreement" && !slices.Contains(PolicyGatePoints, gate.Point) {
		return fmt.Errorf("%w: memory_gate point %q is not one a goal's policy sets (%s)", ErrInvalid,
			gate.Point, strings.Join(PolicyGatePoints, ", "))
	}
	if request.MemoryScope == "" {
		return fmt.Errorf("%w: memory_gate needs a run with a memory scope", ErrInvalid)
	}
	copy := *gate
	request.MemoryGate = &copy
	return nil
}

func (e *Engine) memoryGate(ctx context.Context, j *journal, run Run, request Request, point string,
	graph *GraphProgress) (*provider.Message, error) {
	mode, err := e.memoryMode(run)
	if err != nil {
		return nil, err
	}
	if mode == "off" {
		gate := GateRecall{Point: point, Suppressed: "memory_off"}
		return nil, j.append(Event{Kind: "memory_gate", Gate: &gate, GraphProgress: graph})
	}
	selection := selectBundle(run, request, e.ownerSession(run))
	gate, err := e.gateRecall(ctx, GateRequest{Point: point, Workspace: request.Workspace,
		MemoryScope: request.MemoryScope, RunID: run.ID}, selection.limit)
	if err != nil || gate.Text == "" {
		return nil, err
	}
	message := provider.Message{Role: provider.User, Content: gate.Text, MemoryReference: true}
	gate.Text = ""
	return &message, j.append(Event{Kind: "memory_gate", Gate: &gate, Message: &message, GraphProgress: graph})
}

func graphEnded(state GraphState) bool {
	switch state {
	case GraphCompleted, GraphFailed, GraphCancelled, GraphInterrupted:
		return true
	default:
		return false
	}
}

func detourRun(request Request) bool {
	return request.Goal != nil && request.MemoryScope != ""
}

func (e *Engine) reportedGraph(ctx context.Context, run Run, call provider.ToolCall, output string) (*GraphView, error) {
	switch call.Name {
	case "task_graph_status", "task_graph_cancel":
		var view GraphView
		if json.Unmarshal([]byte(output), &view) != nil || view.ParentRunID != run.ID || !graphEnded(view.State) {
			return nil, nil
		}
		return &view, nil
	case "task_wait", "task_status":
		var result TaskResult
		if json.Unmarshal([]byte(output), &result) != nil || result.GraphID == "" || result.Run.State == Running {
			return nil, nil
		}
		view, err := e.Graph(ctx, run.ID, result.GraphID)
		if errors.Is(err, ErrNotFound) || err == nil && !graphEnded(view.State) {
			return nil, nil
		}
		return &view, err
	}
	return nil, nil
}

func (e *Engine) adoptedGraphs(j *journal, run Run) ([]GraphView, error) {
	views, err := e.Graphs(run.ID)
	if err != nil {
		return nil, err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	var ended []GraphView
	for _, view := range views {
		adopted := graphEnded(view.State)
		for _, node := range view.Nodes {
			_, ok := j.index.adopted[node.RunID]
			adopted = adopted && ok
		}
		if adopted {
			ended = append(ended, view)
		}
	}
	return ended, nil
}

func (e *Engine) detourReturn(ctx context.Context, j *journal, run Run, request Request, state *contextState,
	restated map[string]bool, ended []GraphView) error {
	for _, view := range ended {
		if restated[view.ID] {
			continue
		}
		restated[view.ID] = true
		gate, err := e.memoryGate(ctx, j, run, request, "detour_return", &GraphProgress{GraphID: view.ID, State: view.State})
		if err != nil {
			return err
		}
		if gate != nil {
			state.messages = append(state.messages, *gate)
		}
	}
	return nil
}

func sameRedactedJSON(a, b []byte) bool {
	canonical := func(data []byte) ([]byte, error) {
		d := json.NewDecoder(bytes.NewReader(data))
		d.UseNumber()
		var v any
		if err := d.Decode(&v); err != nil {
			return nil, err
		}
		return json.Marshal(v)
	}
	x, xe := canonical(a)
	y, ye := canonical(b)
	return xe == nil && ye == nil && bytes.Equal(x, y)
}
