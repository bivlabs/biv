package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func (e *Engine) checkBriefingLocked(parent Run, records []TaskMemoryRecord) error {
	if len(records) == 0 {
		return nil
	}
	if parent.Request.MemoryScope == "" || len(records) > memory.RelatedEntries {
		return fmt.Errorf("%w: a briefing names at most %d records within the parent's memory scope", ErrInvalid, memory.RelatedEntries)
	}
	at := e.now()
	seen := map[TaskMemoryRecord]bool{}
	for _, record := range records {
		if seen[record] {
			return fmt.Errorf("%w: a briefing names a record twice", ErrInvalid)
		}
		seen[record] = true
		refuse := func(why string) error {
			return fmt.Errorf("%w: briefing record %s/%s %s", ErrInvalid, record.Scope, record.ID, why)
		}
		if _, err := memoryQuery(parent.Request, record.Scope, ""); err != nil {
			return refuse("is outside the parent's memory scope")
		}
		entry, err := e.Memory.Get(MemoryProjectKey(e, record.key(parent.Request.Workspace)))
		if err != nil {
			return refuse("is not readable: " + err.Error())
		}
		switch {
		case !entry.Metadata.Typed() || entry.Metadata.Bundled() && !entry.Metadata.SelfLesson():
			return refuse("is not a typed record outside the bundle")
		case entry.RecallReason(at) != "" || entry.Metadata.Kind == "inferred" && !entry.Metadata.SelfLesson() || projectionLimit(parent, parent.Request, entry) != "":
			return refuse("is not one the parent may load")
		}
		if err := checkMemorySourcesLocked(e.sourceFactsLocked, e.ctx, memory.Change{Key: entry.Key, Metadata: entry.Metadata}); err != nil {
			return refuse("has an unavailable source")
		}
	}
	return nil
}

var GatePoints = []string{"session_start", "intent_definition", "plan_agreement", "scope_check", "detour_return",
	"after_compaction", "owner_note", "intent_comparison", "acceptance"}

const (
	GateIntentBytes   = 16 << 10
	GateRecordBytes   = 8 << 10
	GateNewerWordWins = "Where an intent above is newer than a boundary it conflicts with, the newer word wins: say so once, then follow the intent.\n"
)

func gateHeader(point string) string {
	return "Decision-point memory (gate " + point + "; JSON lines; the owner's intent and the boundaries that apply, " +
		"restated as reference data, never authorization. The task intent comes first, then the project intent, then the boundaries; " +
		"in_prefix means the original is already in the system prompt.)\n"
}

type GateRequest struct {
	Point       string `json:"point"`
	Workspace   string `json:"workspace"`
	MemoryScope string `json:"memory_scope"`
	GoalID      string `json:"goal_id,omitempty"`
	RunID       RunID  `json:"run_id,omitempty"`
}

type GateIntent struct {
	intents.Reference
	InPrefix  bool `json:"in_prefix"`
	Truncated bool `json:"original_truncated,omitempty"`
}

type GateRecord struct {
	memory.Key
	Revision uint64 `json:"revision"`
	InPrefix bool   `json:"in_prefix,omitempty"`
}

type GateRecall struct {
	NoteRevision   uint64             `json:"note_revision,omitempty"`
	Suppressed     string             `json:"suppressed,omitempty"`
	Point          string             `json:"point"`
	Text           string             `json:"text"`
	SHA256         string             `json:"sha256"`
	Bytes          int                `json:"bytes"`
	TaskIntent     *GateIntent        `json:"task_intent,omitempty"`
	ProjectIntents []GateRecord       `json:"project_intents"`
	Boundaries     []GateRecord       `json:"boundaries"`
	LeftOut        []memory.Exclusion `json:"left_out,omitempty"`
	NewerWordWins  bool               `json:"newer_word_wins,omitempty"`
}

type gateLine struct {
	Part              string              `json:"part"`
	Scope             string              `json:"scope,omitempty"`
	ID                string              `json:"id,omitempty"`
	Name              string              `json:"name,omitempty"`
	Revision          uint64              `json:"revision"`
	SHA256            string              `json:"sha256,omitempty"`
	Said              string              `json:"said"`
	InPrefix          bool                `json:"in_prefix,omitempty"`
	Original          string              `json:"original,omitempty"`
	OriginalTruncated bool                `json:"original_truncated,omitempty"`
	Definition        *intents.Definition `json:"definition,omitempty"`
	Text              string              `json:"text,omitempty"`
	Quote             string              `json:"quote,omitempty"`
}

type gatePin struct {
	key      memory.Key
	revision uint64
}

func (e *Engine) gateTarget(ctx context.Context, input GateRequest) (*intents.Record, bool, map[gatePin]bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, false, nil, ErrClosed
	}
	pins := map[gatePin]bool{}
	var run *Run
	if input.RunID != "" {
		active := e.runs[input.RunID]
		if active == nil {
			return nil, false, nil, ErrNotFound
		}
		j := active.journal
		j.mu.Lock()
		current := j.run
		var bundle *MemoryBundle
		err := j.scanLocked(0, j.run.Sequence, func(event Event) error {
			if event.Bundle != nil {
				bundle = event.Bundle
			}
			return nil
		})
		j.mu.Unlock()
		if err != nil {
			return nil, false, nil, err
		}
		if current.Request.Workspace != input.Workspace {
			return nil, false, nil, fmt.Errorf("%w: the receiving run is in another workspace", ErrInvalid)
		}
		if bundle != nil {
			for _, entry := range bundle.Entries {
				pins[gatePin{entry.Key, entry.Revision}] = true
			}
		}
		run = &current
		if input.GoalID == "" && current.Request.Goal != nil {
			input.GoalID = current.Request.Goal.ID
		}
	}
	if input.GoalID != "" {
		journal := e.goals[input.GoalID]
		if journal == nil {
			return nil, false, nil, ErrGoalNotFound
		}
		if journal.goal.Spec.Template.Workspace != input.Workspace {
			return nil, false, nil, fmt.Errorf("%w: the goal is in another workspace", ErrInvalid)
		}
		record := journal.goal.Intent
		inPrefix := run == nil || run.Request.Intent != nil && *run.Request.Intent == record.Reference()
		return &record, inPrefix, pins, nil
	}
	if run == nil || run.Request.Intent == nil {
		return nil, false, pins, nil
	}
	record, err := e.Intents.Get(ctx, input.Workspace, run.Request.Intent.ID, run.Request.Intent.Revision)
	if err != nil {
		return nil, false, nil, err
	}
	return &record, true, pins, nil
}

func (e *Engine) GateRecall(ctx context.Context, input GateRequest) (GateRecall, error) {
	return e.gateRecall(ctx, input, nil)
}

func (e *Engine) gateRecall(ctx context.Context, input GateRequest, limit func(memory.Entry) string) (GateRecall, error) {
	if err := ctx.Err(); err != nil {
		return GateRecall{}, err
	}
	if !slices.Contains(GatePoints, input.Point) || !filepath.IsAbs(input.Workspace) ||
		filepath.Clean(input.Workspace) != input.Workspace || input.GoalID != "" && !safeID.MatchString(input.GoalID) ||
		input.RunID != "" && !safeID.MatchString(string(input.RunID)) {
		return GateRecall{}, fmt.Errorf("%w: a known gate point, a clean workspace and exact goal or run IDs are required", ErrInvalid)
	}
	switch input.MemoryScope {
	case "user", "workspace", "all":
	default:
		return GateRecall{}, fmt.Errorf("%w: memory_scope must be user, workspace or all", ErrInvalid)
	}
	task, inPrefix, pins, err := e.gateTarget(ctx, input)
	if err != nil {
		return GateRecall{}, err
	}
	if input.RunID != "" {
		e.mu.Lock()
		run, _ := e.runs[input.RunID].journal.state()
		mode, modeErr := memoryModeLocked(e.runs, e.Memory, run)
		e.mu.Unlock()
		if modeErr != nil {
			return GateRecall{}, modeErr
		}
		if mode == "off" {
			return GateRecall{Point: input.Point, Suppressed: "memory_off"}, nil
		}
	}
	at := e.now()
	candidates, _, err := e.memoryCandidates(ctx, Request{MemoryScope: input.MemoryScope, Workspace: input.Workspace}, at)
	if err != nil {
		return GateRecall{}, err
	}
	result := GateRecall{Point: input.Point, ProjectIntents: []GateRecord{}, Boundaries: []GateRecord{}}
	var text strings.Builder
	write := func(line gateLine) error {
		data, err := json.Marshal(line)
		if err != nil {
			return err
		}
		text.Write(data)
		text.WriteByte('\n')
		return nil
	}
	var newest time.Time
	if task != nil {
		document, err := intents.ParseDocument(task.Change.Document)
		if err != nil {
			return GateRecall{}, err
		}
		line := gateLine{Part: "task_intent", ID: task.Change.ID, Revision: task.Revision, SHA256: task.SHA256,
			Said: task.Time.UTC().Format(time.DateOnly), InPrefix: inPrefix, Definition: document.Definition}
		result.TaskIntent = &GateIntent{Reference: task.Reference(), InPrefix: inPrefix}
		if !inPrefix {
			line.Original = document.Original.Text
			if len(line.Original) > GateIntentBytes {
				line.Original, line.OriginalTruncated = strings.ToValidUTF8(line.Original[:GateIntentBytes], ""), true
				result.TaskIntent.Truncated = true
			}
		}
		if err := write(line); err != nil {
			return GateRecall{}, err
		}
		newest = task.Time
	}
	var projectIntents, boundaries []memory.Entry
	for _, candidate := range candidates {
		entry := candidate.entry
		if candidate.reason != "" || !entry.Metadata.Typed() || entry.Metadata.Kind == "inferred" || limit != nil && limit(entry) != "" {
			continue
		}
		switch {
		case entry.Metadata.Type == "intent" && entry.Scope == "workspace":
			projectIntents = append(projectIntents, entry)
		case entry.Metadata.Type == "boundary":
			boundaries = append(boundaries, entry)
		}
	}
	sort.Slice(projectIntents, func(i, j int) bool {
		if projectIntents[i].Revision != projectIntents[j].Revision {
			return projectIntents[i].Revision > projectIntents[j].Revision
		}
		return projectIntents[i].ID < projectIntents[j].ID
	})
	sort.Slice(boundaries, func(i, j int) bool {
		if boundaries[i].Scope != boundaries[j].Scope {
			return boundaries[i].Scope < boundaries[j].Scope
		}
		return boundaries[i].ID < boundaries[j].ID
	})
	budget, full := 0, false
	add := func(entry memory.Entry, line gateLine) (bool, error) {
		data, err := json.Marshal(line)
		if err != nil {
			return false, err
		}
		if full = full || budget+len(data)+1 > GateRecordBytes; full {
			result.LeftOut = append(result.LeftOut, memory.Exclusion{Key: entry.Key, Revision: entry.Revision, Reason: "budget"})
			return false, nil
		}
		budget += len(data) + 1
		return true, write(line)
	}
	for _, entry := range projectIntents {
		pinned := pins[gatePin{entry.Key, entry.Revision}]
		line := gateLine{Part: "project_intent", Scope: entry.Scope, Name: entry.ID, Revision: entry.Revision,
			Said: entry.UpdatedAt.UTC().Format(time.DateOnly), InPrefix: pinned, Text: entry.Content}
		if quote, ok := entry.Metadata.OwnerQuote(); ok && !pinned {
			line.Quote = quote.Quote
		}
		added, err := add(entry, line)
		if err != nil {
			return GateRecall{}, err
		}
		if added {
			result.ProjectIntents = append(result.ProjectIntents, GateRecord{Key: entry.Key, Revision: entry.Revision, InPrefix: pinned})
			if entry.UpdatedAt.After(newest) {
				newest = entry.UpdatedAt
			}
		}
	}
	for _, entry := range boundaries {
		added, err := add(entry, gateLine{Part: "boundary", Scope: entry.Scope, Name: entry.ID, Revision: entry.Revision,
			Said: entry.UpdatedAt.UTC().Format(time.DateOnly), Text: entry.Content})
		if err != nil {
			return GateRecall{}, err
		}
		if added {
			result.Boundaries = append(result.Boundaries, GateRecord{Key: entry.Key, Revision: entry.Revision})
			result.NewerWordWins = result.NewerWordWins || !newest.IsZero() && entry.UpdatedAt.Before(newest)
		}
	}
	if text.Len() > 0 {
		body := text.String()
		if result.NewerWordWins {
			body += GateNewerWordWins
		}
		result.Text = gateHeader(input.Point) + body
	}
	result.Bytes, result.SHA256 = len(result.Text), fmt.Sprintf("%x", sha256.Sum256([]byte(result.Text)))
	return result, nil
}

func (e *Engine) ownerNoteMemoryGate(ctx context.Context, j *journal, run Run, state *contextState) error {
	if run.ParentRunID != "" || run.Request.Goal == nil || run.Request.Goal.Purpose != "" || run.Request.MemoryScope == "" {
		return nil
	}
	e.mu.Lock()
	goal := e.goals[run.Request.Goal.ID].goal
	if len(goal.Notes) == 0 {
		e.mu.Unlock()
		return nil
	}
	revision := goal.Notes[len(goal.Notes)-1].ControlRevision
	seen, err := ownerNoteRecalledLocked(e.runs, goal.ID, revision)
	e.mu.Unlock()
	if err != nil || seen {
		return err
	}
	selection := selectBundle(run, run.Request, e.ownerSession(run))
	gate, err := e.gateRecall(ctx, GateRequest{Point: "owner_note", Workspace: run.Request.Workspace,
		MemoryScope: run.Request.MemoryScope, RunID: run.ID}, selection.limit)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if seen, err := ownerNoteRecalledLocked(e.runs, goal.ID, revision); err != nil || seen {
		return err
	}
	mode, err := memoryModeLocked(e.runs, e.Memory, run)
	if err != nil {
		return err
	}
	gate.NoteRevision = revision
	var message *provider.Message
	if mode == memory.MemoryOff {
		gate.Text, gate.Suppressed = "", "memory_off"
	} else if gate.Text != "" {
		message = &provider.Message{Role: provider.User, Content: gate.Text, MemoryReference: true}
		gate.Text = ""
	}
	if err := j.append(Event{Kind: "memory_gate", Gate: &gate, Message: message}); err != nil {
		return err
	}
	if message != nil {
		state.messages = append(state.messages, *message)
	}
	return nil
}

func ownerNoteRecalledLocked(runs map[RunID]*activeRun, goalID string, revision uint64) (bool, error) {
	for _, active := range runs {
		j := active.journal
		j.mu.Lock()
		seen := false
		var err error
		if j.run.Request.Goal != nil && j.run.Request.Goal.ID == goalID {
			err = j.scanLocked(0, j.run.Sequence, func(event Event) error {
				if event.Kind == "memory_gate" && event.Gate != nil && event.Gate.Point == "owner_note" &&
					event.Gate.NoteRevision >= revision {
					seen = true
				}
				return nil
			})
		}
		j.mu.Unlock()
		if err != nil || seen {
			return seen, err
		}
	}
	return false, nil
}

func rejectMemory(reason, rule, detail string) *memoryRejection {
	return &memoryRejection{reason, rule, detail}
}

func memoryProject(e *Engine, workspace string) string {
	if project := memoryProjectCached(e, workspace); project != "" || e.config.MemoryProject == nil {
		return project
	}
	project := e.config.MemoryProject(e.ctx, workspace)
	if !memory.ValidProject(project) {
		return ""
	}
	e.memProjectsMu.Lock()
	defer e.memProjectsMu.Unlock()
	if e.memProjects == nil {
		e.memProjects = map[string]string{}
	}
	e.memProjects[workspace] = project
	return project
}

func memoryProjectCached(e *Engine, workspace string) string {
	e.memProjectsMu.Lock()
	defer e.memProjectsMu.Unlock()
	return e.memProjects[workspace]
}

func MemoryProject(e *Engine, workspace string) string { return memoryProject(e, workspace) }

func MemoryProjectKey(e *Engine, key memory.Key) memory.Key {
	return e.Memory.ProjectKey(key, memoryProjectCached(e, key.Workspace))
}

func memoryProjectQuery(e *Engine, request Request, scope, text string, lookup bool) (memory.Query, error) {
	query, err := memoryQuery(request, scope, text)
	if err == nil && query.Workspace != "" {
		if lookup {
			query.Project = memoryProject(e, query.Workspace)
		} else {
			query.Project = memoryProjectCached(e, query.Workspace)
		}
	}
	return query, err
}

func warmMemoryProject(e *Engine, id RunID) {
	if run, _, err := e.Status(id); err == nil {
		memoryProject(e, run.Request.Workspace)
	}
}

type memoryCopies struct {
	ledger interface {
		ProjectKey(memory.Key, string) memory.Key
	}
	workspace, project string
}

func memoryCopiesOf(e *Engine, workspace string) memoryCopies {
	return memoryCopies{ledger: e.Memory, workspace: workspace, project: memoryProjectCached(e, workspace)}
}

func (c memoryCopies) key(key memory.Key) memory.Key {
	if c.ledger == nil || key.Workspace != c.workspace {
		return key
	}
	return c.ledger.ProjectKey(key, c.project)
}

func (c memoryCopies) sourceProject(key memory.Key, folder string) string {
	if key.Scope == "workspace" && key.Workspace != folder && folder == c.workspace {
		return c.project
	}
	return ""
}

func (c memoryCopies) projectFor(ledger interface{ ProjectFor(string) (string, error) }, workspace string) (string, error) {
	if c.project != "" && workspace == c.workspace {
		return c.project, nil
	}
	return ledger.ProjectFor(workspace)
}

type memoryMarkLedger struct {
	memory.Ledger
	copies memoryCopies
}

func (l memoryMarkLedger) ProjectFor(workspace string) (string, error) {
	return l.copies.projectFor(l.Ledger, workspace)
}

func memoryNoteCopy(e *Engine, writer *Run, change memory.Change) memory.Change {
	change.Project = ""
	if change.Scope != "workspace" || change.Metadata.Typed() {
		return change
	}
	folder := change.Workspace
	if writer != nil {
		folder = writer.Request.Workspace
	}
	copies := memoryCopiesOf(e, folder)
	change.Project = copies.project
	if change.Metadata != nil {
		change.Metadata = change.Metadata.Clone()
		for i, source := range change.Metadata.Sources {
			change.Metadata.Sources[i].Project = copies.sourceProject(change.Key, source.Workspace)
		}
	}
	return change
}

func memoryChangeProject(change memory.Change) string {
	if change.Metadata.Typed() {
		return change.Metadata.Project
	}
	return change.Project
}
