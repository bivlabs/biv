package client

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/internal/protocol"
)

const MemoryExtractionIdle = 10 * time.Minute

const (
	memoryEventTextLimit   = 16 << 10
	memoryPromptTextLimit  = 160 << 10
	memoryRecordsTextLimit = 32 << 10
	memoryHeaderPrefix     = "Biv memory extraction v1 "
)

type MemoryPosition struct {
	RunID    string `json:"run_id,omitempty"`
	Sequence uint64 `json:"sequence,omitempty"`
}

func (p MemoryPosition) String() string {
	if p.RunID == "" {
		return "start"
	}
	return p.RunID + ":" + strconv.FormatUint(p.Sequence, 10)
}

func parseMemoryPosition(text string) (MemoryPosition, bool) {
	if text == "start" {
		return MemoryPosition{}, true
	}
	run, sequence, found := strings.Cut(text, ":")
	n, err := strconv.ParseUint(sequence, 10, 64)
	if !found || err != nil || n == 0 || protocol.ValidateID(run) != nil {
		return MemoryPosition{}, false
	}
	return MemoryPosition{RunID: run, Sequence: n}, true
}

type MemoryExtraction struct {
	Workspace string                      `json:"workspace"`
	SessionID string                      `json:"session_id"`
	From      MemoryPosition              `json:"from"`
	Through   MemoryPosition              `json:"through"`
	Events    int                         `json:"events"`
	RunID     string                      `json:"run_id,omitempty"`
	Decision  *protocol.MemoryDecision    `json:"decision,omitempty"`
	Memory    protocol.MemoryChangeCounts `json:"memory"`
	Mode      protocol.MemoryMode         `json:"mode,omitempty"`
	Skipped   string                      `json:"skipped,omitempty"`
	Excluded  int                         `json:"excluded,omitempty"`
	Unknown   int                         `json:"unknown,omitempty"`
}

type MemoryExtractionError struct {
	RunID string
	State protocol.State
	Cause string
}

func (e *MemoryExtractionError) Error() string {
	if e.Cause == "" {
		return fmt.Sprintf("memory extraction run %s ended %s", e.RunID, e.State)
	}
	return fmt.Sprintf("memory extraction run %s ended %s: %s", e.RunID, e.State, e.Cause)
}

func (c *Client) DecideMemory(ctx context.Context, runID string) (protocol.MemoryDecision, error) {
	if err := protocol.ValidateID(runID); err != nil {
		return protocol.MemoryDecision{}, err
	}
	body, err := json.Marshal(protocol.MemoryDecisionRequest{RunID: runID, IdentityBaseline: protocol.IdentityDraft})
	if err != nil {
		return protocol.MemoryDecision{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/memory/proposals", body)
	if err != nil {
		return protocol.MemoryDecision{}, err
	}
	var decision protocol.MemoryDecision
	if err := json.Unmarshal(data, &decision); err != nil {
		return protocol.MemoryDecision{}, err
	}
	if decision.RunID != runID {
		return protocol.MemoryDecision{}, fmt.Errorf("%w: memory decision names another run", protocol.ErrProtocol)
	}
	return decision, nil
}

type workspaceRun struct {
	ID           string         `json:"id"`
	State        protocol.State `json:"state"`
	Error        string         `json:"error"`
	SessionID    string         `json:"session_id"`
	SessionIndex int            `json:"session_index"`
	ParentRunID  string         `json:"parent_run_id"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
	Request      struct {
		RequestID string `json:"request_id"`
		Workspace string `json:"workspace"`
		Mode      string `json:"mode"`
		Prompt    string `json:"prompt"`
		Provider  string `json:"provider"`
		Auth      string `json:"auth"`
		Model     string `json:"model"`
		MaxTurns  int    `json:"max_turns"`
	} `json:"request"`
}

type extractionRun struct {
	run           workspaceRun
	session       string
	from, through MemoryPosition
}

type memoryRuns struct {
	conversation map[string][]workspaceRun
	extractions  []extractionRun
}

func memoryHeader(session string, from, through MemoryPosition) string {
	return fmt.Sprintf("%ssession=%s from=%s through=%s", memoryHeaderPrefix, session, from, through)
}

func parseMemoryHeader(prompt string) (string, MemoryPosition, MemoryPosition, bool) {
	line, _, _ := strings.Cut(prompt, "\n")
	rest, found := strings.CutPrefix(line, memoryHeaderPrefix)
	fields := strings.Fields(rest)
	if !found || len(fields) != 3 {
		return "", MemoryPosition{}, MemoryPosition{}, false
	}
	session, ok1 := strings.CutPrefix(fields[0], "session=")
	fromText, ok2 := strings.CutPrefix(fields[1], "from=")
	throughText, ok3 := strings.CutPrefix(fields[2], "through=")
	from, ok4 := parseMemoryPosition(fromText)
	through, ok5 := parseMemoryPosition(throughText)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || protocol.ValidateID(session) != nil || through.RunID == "" {
		return "", MemoryPosition{}, MemoryPosition{}, false
	}
	return session, from, through, true
}

func (c *Client) memoryRuns(ctx context.Context, workspace string) (memoryRuns, error) {
	listed, err := c.List(ctx)
	if err != nil {
		return memoryRuns{}, err
	}
	runs := memoryRuns{conversation: map[string][]workspaceRun{}}
	for _, run := range listed {
		raw, err := json.Marshal(run)
		if err != nil {
			return memoryRuns{}, err
		}
		var w workspaceRun
		if err := json.Unmarshal(raw, &w); err != nil {
			return memoryRuns{}, fmt.Errorf("%w: run record: %w", protocol.ErrProtocol, err)
		}
		if w.ParentRunID != "" || filepath.Clean(w.Request.Workspace) != workspace {
			continue
		}
		if protocol.MemoryExtractionRequestID(w.Request.RequestID) {
			session, from, through, ok := parseMemoryHeader(w.Request.Prompt)
			if ok && w.Request.Mode == "plan" && w.Request.MaxTurns == 1 {
				runs.extractions = append(runs.extractions, extractionRun{run: w, session: session, from: from, through: through})
			}
			continue
		}
		if w.SessionID != "" {
			runs.conversation[w.SessionID] = append(runs.conversation[w.SessionID], w)
		}
	}
	for _, session := range runs.conversation {
		sort.SliceStable(session, func(i, j int) bool { return session[i].SessionIndex < session[j].SessionIndex })
	}
	sort.SliceStable(runs.extractions, func(i, j int) bool {
		return runs.extractions[i].run.CreatedAt.Before(runs.extractions[j].run.CreatedAt)
	})
	return runs, nil
}

func (c *Client) waitRun(ctx context.Context, id string) (protocol.Run, error) {
	if _, err := c.Events(ctx, id, 0, func(protocol.Event) error { return nil }); err != nil {
		return protocol.Run{}, err
	}
	return c.Snapshot(ctx, id)
}

func (c *Client) memoryPosition(ctx context.Context, extractions []extractionRun, session string) (MemoryPosition, error) {
	var newest *extractionRun
	for i := range extractions {
		e := &extractions[i]
		if e.session != session {
			continue
		}
		if e.run.State == protocol.Running {
			run, err := c.waitRun(ctx, e.run.ID)
			if err != nil {
				return MemoryPosition{}, err
			}
			e.run.State = run.State
		}
		if e.run.State == protocol.Completed {
			newest = e
		}
	}
	if newest == nil {
		return MemoryPosition{}, nil
	}
	_, err := c.DecideMemory(ctx, newest.run.ID)
	var refused *HTTPError
	switch {
	case errors.As(err, &refused) && (refused.Status == http.StatusBadRequest || refused.Status == http.StatusNotFound):
		return newest.from, nil
	case err != nil:
		return MemoryPosition{}, err
	}
	return newest.through, nil
}

type memoryEvent struct {
	before   MemoryPosition
	runID    string
	sequence uint64
	role     string
	speaker  string
	text     string
	pasted   []protocol.TextSpan
}

func memoryEventOf(event protocol.Event) (memoryEvent, bool) {
	raw, err := json.Marshal(event)
	if err != nil {
		return memoryEvent{}, false
	}
	var body struct {
		Message *struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"message"`
		Instruction *struct {
			Text string `json:"text"`
		} `json:"instruction"`
		Answer *struct {
			Text string `json:"text"`
		} `json:"answer"`
		TaskMessage json.RawMessage `json:"task_message"`
		Owner       *struct {
			Pasted []protocol.TextSpan `json:"pasted"`
		} `json:"owner"`
	}
	if json.Unmarshal(raw, &body) != nil || len(body.TaskMessage) != 0 && string(body.TaskMessage) != "null" {
		return memoryEvent{}, false
	}
	e := memoryEvent{runID: event.RunID, sequence: event.Sequence, speaker: "user"}
	switch {
	case body.Instruction != nil:
		if event.Kind != "instruction_queued" {
			return memoryEvent{}, false
		}
		e.role, e.text = "instruction", body.Instruction.Text
	case body.Answer != nil:
		e.role, e.text = "answer", body.Answer.Text
	case body.Message != nil && event.Kind == "message" && (body.Message.Role == "user" || body.Message.Role == "assistant"):
		e.role, e.text = body.Message.Role, body.Message.Content
		if e.role == "assistant" {
			e.speaker = "agent"
		}
	default:
		return memoryEvent{}, false
	}
	if strings.TrimSpace(e.text) == "" {
		return memoryEvent{}, false
	}
	if body.Owner != nil {
		e.speaker, e.pasted = "owner", body.Owner.Pasted
	}
	return e, true
}

var (
	errMemoryBudget = errors.New("memory extraction prompt budget reached")
	errMemoryBound  = errors.New("memory extraction bound reached")
)

func (c *Client) memoryEvents(ctx context.Context, conversation []workspaceRun, from, bound MemoryPosition) ([]memoryEvent, MemoryPosition, bool, error) {
	start, after := 0, uint64(0)
	if from.RunID != "" {
		start = slices.IndexFunc(conversation, func(r workspaceRun) bool { return r.ID == from.RunID })
		if start < 0 {
			return nil, from, false, fmt.Errorf("%w: the extraction position names a run outside the session", protocol.ErrProtocol)
		}
		after = from.Sequence
	}
	end := len(conversation)
	if bound.RunID != "" {
		end = slices.IndexFunc(conversation, func(r workspaceRun) bool { return r.ID == bound.RunID }) + 1
		if end == 0 {
			return nil, from, false, fmt.Errorf("%w: the extraction bound names a run outside the session", protocol.ErrProtocol)
		}
	}
	var events []memoryEvent
	through, used := from, 0
	for i := start; i < end; i++ {
		run := conversation[i]
		last := run.ID == bound.RunID
		if run.State == protocol.Running && !last {
			break
		}
		cursor := uint64(0)
		if i == start {
			cursor = after
		}
		if last && cursor >= bound.Sequence {
			break
		}
		_, err := c.Events(ctx, run.ID, cursor, func(event protocol.Event) error {
			if e, ok := memoryEventOf(event); ok {
				size := min(len(e.text), memoryEventTextLimit)
				if len(events) == protocol.MaxMemorySources || used+size > memoryPromptTextLimit && len(events) > 0 {
					return errMemoryBudget
				}
				e.before = through
				used += size
				events = append(events, e)
			}
			through = MemoryPosition{RunID: run.ID, Sequence: event.Sequence}
			if last && event.Sequence >= bound.Sequence {
				return errMemoryBound
			}
			return nil
		})
		if errors.Is(err, errMemoryBudget) {
			return events, through, true, nil
		}
		if errors.Is(err, errMemoryBound) {
			break
		}
		if err != nil {
			return nil, from, false, err
		}
	}
	return events, through, false, nil
}

func memoryManifest(session string, events []memoryEvent) protocol.MemoryExtraction {
	m := protocol.MemoryExtraction{SessionID: session, Sources: make([]protocol.MemorySourceRef, len(events))}
	for i, e := range events {
		m.Sources[i] = protocol.MemorySourceRef{RunID: e.runID, Sequence: e.sequence}
	}
	return m
}

func (c *Client) eligibleMemoryEvents(ctx context.Context, conversation []workspaceRun, result *MemoryExtraction, bound MemoryPosition, control protocol.MemoryControl) ([]memoryEvent, MemoryPosition, error) {
	var selected []memoryEvent
	cursor, used := result.From, 0
	for {
		events, through, more, err := c.memoryEvents(ctx, conversation, cursor, bound)
		if err != nil {
			return nil, cursor, err
		}
		if len(events) == 0 {
			return selected, through, nil
		}
		q := protocol.MemoryEligibilityRequest{Workspace: result.Workspace, MemoryExtraction: memoryManifest(result.SessionID, events)}
		check, err := c.MemorySourceEligibility(ctx, q)
		if err != nil {
			return nil, cursor, err
		}
		result.Mode = check.Mode
		if check.Mode != protocol.MemoryModeOn {
			result.Skipped = "learning_disabled"
			return nil, result.From, nil
		}
		if check.ControlRevision != control.Revision {
			result.Skipped = "control_changed"
			return nil, result.From, nil
		}
		for i, row := range check.Sources {
			switch row.Status {
			case "excluded":
				result.Excluded++
			case "unknown":
				result.Unknown++
			case "eligible":
				e := events[i]
				size := min(memoryEventTextLimit, len(e.text))
				if used+size > memoryPromptTextLimit {
					return selected, e.before, nil
				}
				used += size
				selected = append(selected, e)
			}
		}
		if !more {
			if len(selected) == 0 {
				result.Skipped = "no_eligible_sources"
			}
			return selected, through, nil
		}
		cursor = through
	}
}

func spansText(spans []protocol.TextSpan) string {
	parts := make([]string, len(spans))
	for i, span := range spans {
		parts[i] = strconv.Itoa(span.Start) + "-" + strconv.Itoa(span.End)
	}
	return strings.Join(parts, ",")
}

func renderMemoryEvent(b *strings.Builder, e memoryEvent) {
	length := utf8.RuneCountInString(e.text)
	shown := e.text
	if len(shown) > memoryEventTextLimit {
		shown = strings.ToValidUTF8(shown[:memoryEventTextLimit], "")
	}
	fmt.Fprintf(b, "<event run_id=%q sequence=\"%d\" role=%q speaker=%q chars=\"0-%d\"", e.runID, e.sequence, e.role, e.speaker, length)
	if len(e.pasted) > 0 {
		fmt.Fprintf(b, " pasted=%q", spansText(e.pasted))
	}
	if shown != e.text {
		fmt.Fprintf(b, " shown=\"0-%d\"", utf8.RuneCountInString(shown))
	}
	b.WriteString(">\n")
	offset := 0
	for _, line := range strings.SplitAfter(shown, "\n") {
		if line == "" {
			continue
		}
		fmt.Fprintf(b, "@%d|%s\n", offset, strings.TrimSuffix(line, "\n"))
		offset += utf8.RuneCountInString(line)
	}
	b.WriteString("</event>\n")
}

func presumption(entry protocol.MemoryEntry) string {
	m := entry.Metadata
	if m.Kind != "inferred" || !slices.Contains(protocol.MemoryPresumptionTypes, m.Type) || m.SelfLesson() {
		return ""
	}
	switch m.State {
	case "held":
		return "held"
	case "active":
		return "in use"
	}
	return ""
}

func (c *Client) memoryRecordsText(ctx context.Context, workspace, scope string) (string, *protocol.MemoryEntry, error) {
	if scope == "" {
		return "", nil, nil
	}
	if scope == "user" {
		workspace = ""
	}
	snapshot, err := c.Memory(ctx, protocol.MemoryQuery{Scope: scope, Workspace: workspace, IncludeInactive: true})
	if err != nil {
		return "", nil, err
	}
	inactive := map[protocol.MemoryKey]bool{}
	for _, excluded := range snapshot.Excluded {
		inactive[excluded.MemoryKey] = true
	}
	entries := slices.Clone(snapshot.Entries)
	order := func(e protocol.MemoryEntry) int { return slices.Index(protocol.MemoryTypes, e.Metadata.Type) }
	revisable := func(e protocol.MemoryEntry) bool {
		return presumption(e) == "held" || e.Metadata.SelfLesson()
	}
	entries = slices.DeleteFunc(entries, func(e protocol.MemoryEntry) bool {
		return e.Retracted || !e.Metadata.Typed() || inactive[e.MemoryKey] && !revisable(e)
	})
	sort.SliceStable(entries, func(i, j int) bool { return order(entries[i]) < order(entries[j]) })
	var b strings.Builder
	for _, entry := range entries {
		fields := map[string]any{"name": entry.ID, "scope": entry.Scope, "type": entry.Metadata.Type,
			"revision": entry.Revision, "kind": entry.Metadata.Kind, "state": entry.Metadata.State, "content": entry.Content}
		if mark := presumption(entry); mark != "" {
			fields["presumption"] = mark
		}
		if entry.Metadata.SelfLesson() {
			fields["subject"], fields["side"] = entry.Metadata.Subject, entry.Metadata.Side
		}
		line, err := json.Marshal(fields)
		if err != nil {
			return "", nil, err
		}
		if b.Len()+len(line)+1 > memoryRecordsTextLimit {
			break
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	return b.String(), snapshot.Identity(), nil
}

func writeIdentity(prompt *strings.Builder, record *protocol.MemoryEntry) {
	if record == nil {
		prompt.WriteString("\n\nCurrent identity (the built-in draft; no identity record yet):\n" + protocol.IdentityDraft + "\n")
		return
	}
	fmt.Fprintf(prompt, "\n\nCurrent identity (record %s, revision %d):\n%s\n", record.ID, record.Revision, record.Metadata.Detail)
}

func (c *Client) memoryExtractionRoute(ctx context.Context, conversation []workspaceRun, request *protocol.Request) error {
	slots, err := c.ModelSlots(ctx)
	if err != nil {
		return err
	}
	for _, name := range []string{"light", "plan"} {
		if slices.ContainsFunc(slots, func(slot protocol.ModelSlot) bool { return slot.Name == name }) {
			request.ModelSlot = name
			return nil
		}
	}
	for i := len(conversation) - 1; i >= 0; i-- {
		r := conversation[i].Request
		if r.Provider != "" && r.Auth != "" && r.Model != "" {
			request.Provider, request.Auth, request.Model = r.Provider, r.Auth, r.Model
			return nil
		}
	}
	return fmt.Errorf("%w: no light or plan slot or session route for the memory extraction", protocol.ErrInvalid)
}

func (c *Client) ExtractMemory(ctx context.Context, workspace, session string) (MemoryExtraction, error) {
	return c.extractSession(ctx, workspace, session, MemoryPosition{})
}

func (c *Client) ExtractMemoryThrough(ctx context.Context, workspace, session string, through MemoryPosition) (MemoryExtraction, error) {
	if protocol.ValidateID(through.RunID) != nil || through.Sequence == 0 {
		return MemoryExtraction{}, fmt.Errorf("%w: a bounded memory extraction needs a run and a sequence", protocol.ErrInvalid)
	}
	return c.extractSession(ctx, workspace, session, through)
}

func (c *Client) extractSession(ctx context.Context, workspace, session string, bound MemoryPosition) (MemoryExtraction, error) {
	workspace = filepath.Clean(workspace)
	if !filepath.IsAbs(workspace) || protocol.ValidateID(session) != nil {
		return MemoryExtraction{}, fmt.Errorf("%w: memory extraction needs an absolute workspace and a session ID", protocol.ErrInvalid)
	}
	runs, err := c.memoryRuns(ctx, workspace)
	if err != nil {
		return MemoryExtraction{}, err
	}
	return c.extractMemory(ctx, runs, workspace, session, bound)
}

func (c *Client) extractMemory(ctx context.Context, runs memoryRuns, workspace, session string, bound MemoryPosition) (MemoryExtraction, error) {
	result := MemoryExtraction{Workspace: workspace, SessionID: session}
	conversation := runs.conversation[session]
	if len(conversation) == 0 {
		return result, fmt.Errorf("%w: no conversation session %s in %s", protocol.ErrInvalid, session, workspace)
	}
	from, err := c.memoryPosition(ctx, runs.extractions, session)
	if err != nil {
		return result, err
	}
	result.From, result.Through = from, from
	control, err := c.MemoryControls(ctx, workspace, session)
	if err != nil {
		return result, err
	}
	result.Mode = control.Mode
	if control.Mode != protocol.MemoryModeOn {
		result.Skipped = "learning_disabled"
		return result, nil
	}
	events, through, err := c.eligibleMemoryEvents(ctx, conversation, &result, bound, control)
	if err != nil || len(events) == 0 {
		return result, err
	}
	for len(events) != 0 {
		n, end := len(events), through
		if n > protocol.MaxMemorySources {
			n, end = protocol.MaxMemorySources, events[protocol.MaxMemorySources].before
		}
		err := c.extractMemoryBatch(ctx, conversation, events[:n], end, control.MemoryScope, &result)
		if err != nil {
			return result, err
		}
		events = events[n:]
	}
	return result, nil
}

func (c *Client) extractMemoryBatch(ctx context.Context, conversation []workspaceRun, events []memoryEvent, through MemoryPosition, scope string, result *MemoryExtraction) error {
	records, identity, err := c.memoryRecordsText(ctx, result.Workspace, scope)
	if err != nil {
		return err
	}
	var prompt strings.Builder
	prompt.WriteString(memoryHeader(result.SessionID, result.Through, through))
	writeIdentity(&prompt, identity)
	prompt.WriteString("\n\nExisting typed records (add new topics. Never merge a memory-list note; retract only a contradicted presumption. To confirm a held presumption or leave a newer note beside a changed note for the user to settle, revise by name instead of adding duplicates):\n")
	if records == "" {
		records = "(none)\n"
	}
	prompt.WriteString(records)
	prompt.WriteString("\nConversation events:\n")
	for _, e := range events {
		renderMemoryEvent(&prompt, e)
	}
	request := protocol.Request{RequestID: protocol.MemoryExtractionPrefix + rand.Text(), Workspace: result.Workspace,
		Mode: "plan", MaxTurns: 1, MaxTokens: 8192, Timeout: 180,
		Instructions: protocol.MemoryExtractionInstructions(), Prompt: prompt.String()}
	manifest := memoryManifest(result.SessionID, events)
	request.MemoryExtraction = &manifest
	if err := c.memoryExtractionRoute(ctx, conversation, &request); err != nil {
		return err
	}
	run, err := c.Submit(ctx, request)
	if err != nil {
		return err
	}
	result.RunID = run.ID
	if run, err = c.waitRun(ctx, result.RunID); err != nil {
		return stopExtraction(ctx, c, result.RunID, err)
	}
	if run.State != protocol.Completed {
		return &MemoryExtractionError{RunID: run.ID, State: run.State, Cause: run.Error}
	}
	decision, err := c.DecideMemory(ctx, run.ID)
	if err != nil {
		return err
	}
	result.Through, result.Events, result.Decision = through, result.Events+len(events), &decision
	counts := protocol.CountMemoryDecision(decision)
	result.Memory.Added += counts.Added
	result.Memory.Corrected += counts.Corrected
	result.Memory.Retracted += counts.Retracted
	result.Memory.Unresolved += counts.Unresolved
	result.Memory.Presumed += counts.Presumed
	result.Memory.Identity += counts.Identity
	return nil
}

func stopExtraction(ctx context.Context, c *Client, id string, err error) error {
	if ctx.Err() == nil {
		return err
	}
	stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return errors.Join(err, c.Cancel(stop, id))
}

func (c *Client) LatestSession(ctx context.Context, workspace string) (string, error) {
	runs, err := c.memoryRuns(ctx, filepath.Clean(workspace))
	if err != nil {
		return "", err
	}
	latest, session := time.Time{}, ""
	for id, conversation := range runs.conversation {
		if created := conversation[len(conversation)-1].CreatedAt; session == "" || created.After(latest) {
			latest, session = created, id
		}
	}
	return session, nil
}
