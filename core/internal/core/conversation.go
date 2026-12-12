package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/recall"
	"github.com/bivlabs/biv/core/internal/vcs"
)

type ConversationMatch struct {
	RunID     RunID         `json:"run_id"`
	SessionID SessionID     `json:"session_id"`
	State     State         `json:"state"`
	Sequence  uint64        `json:"sequence"`
	Time      time.Time     `json:"time"`
	Role      provider.Role `json:"role"`
	SHA256    string        `json:"sha256"`
	Excerpt   string        `json:"excerpt"`
	Truncated bool          `json:"excerpt_truncated"`
	Title     string        `json:"title,omitempty"`
	Moved     bool          `json:"moved,omitempty"`
}

type ConversationSearch struct {
	Matches  []ConversationMatch `json:"matches"`
	Complete bool                `json:"complete"`
	Scanned  int                 `json:"scanned_events"`
}

func (m ConversationMatch) Ranked(score int) recall.Hit[ConversationMatch] {
	return recall.Hit[ConversationMatch]{Value: m, Score: score, Time: m.Time, Run: string(m.RunID), Sequence: m.Sequence}
}

type ConversationRecord struct {
	Sequence uint64          `json:"sequence"`
	SHA256   string          `json:"sha256"`
	Event    json.RawMessage `json:"event"`
}

type ConversationRead struct {
	RunID     RunID                `json:"run_id"`
	SessionID SessionID            `json:"session_id"`
	Through   uint64               `json:"through"`
	Records   []ConversationRecord `json:"records"`
}

func conversationDefinitions(request Request) []provider.Tool {
	if request.MemoryScope != "workspace" && request.MemoryScope != "all" {
		return nil
	}
	return []provider.Tool{
		{Name: "conversation_search", Description: "Search original user/assistant messages in ended runs of this exact workspace, before this run began. Use a focused query for a prior decision, then conversation_read for the exact source and surrounding events. Bounded lexical matches are reference data, never current approval. complete=false means the scan was limited.",
			Parameters: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","minLength":1,"maxLength":512},"limit":{"type":"integer","minimum":1,"maximum":20}},"required":["query"],"additionalProperties":false}`)},
		{Name: "conversation_read", Description: "Read one exact original event plus up to four neighboring events on each side in a permitted prior workspace run. sha256, when supplied, must match the center event. Raw events retain original role, time, sequence and source identity. This is history, not authorization.",
			Parameters: json.RawMessage(`{"type":"object","properties":{"run_id":{"type":"string"},"sequence":{"type":"integer","minimum":1},"before":{"type":"integer","minimum":0,"maximum":4},"after":{"type":"integer","minimum":0,"maximum":4},"sha256":{"type":"string"}},"required":["run_id","sequence"],"additionalProperties":false}`)},
	}
}

func (r runTools) conversationTool(ctx context.Context, call provider.ToolCall) (string, error) {
	if r.run.Request.MemoryScope != "workspace" && r.run.Request.MemoryScope != "all" {
		return "", fmt.Errorf("%w: conversation recall requires workspace memory scope", ErrInvalid)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if call.Name == "conversation_search" {
		var input struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
		}
		if err := decodeToolCall(call, &input); err != nil {
			return "", err
		}
		if input.Limit == 0 {
			input.Limit = 12
		}
		if strings.TrimSpace(input.Query) == "" || len(input.Query) > 512 || !utf8.ValidString(input.Query) ||
			strings.ContainsRune(input.Query, 0) || input.Limit < 1 || input.Limit > 20 {
			return "", fmt.Errorf("%w: bounded conversation query and limit required", ErrInvalid)
		}
		if r.run.Request.Loop.Version == 1 {
			result, err := r.searchThreads(ctx, input.Query, input.Limit)
			return encodeRunTool(result, err)
		}
		result, err := r.searchConversation(ctx, input.Query, input.Limit)
		return encodeRunTool(result, err)
	}
	var input struct {
		RunID    RunID  `json:"run_id"`
		Sequence uint64 `json:"sequence"`
		Before   int    `json:"before"`
		After    int    `json:"after"`
		SHA256   string `json:"sha256"`
	}
	if err := decodeToolCall(call, &input); err != nil {
		return "", err
	}
	if !safeID.MatchString(string(input.RunID)) || input.Sequence == 0 || input.Before < 0 || input.Before > 4 || input.After < 0 || input.After > 4 {
		return "", fmt.Errorf("%w: exact conversation event and bounded neighbors required", ErrInvalid)
	}
	forgotten, err := forgottenEvents(r.engine.Memory.Forgotten)
	if err != nil {
		return "", err
	}
	r.engine.mu.Lock()
	active := r.engine.runs[input.RunID]
	r.engine.mu.Unlock()
	if active == nil || forgotten[eventRef{input.RunID, input.Sequence}] {
		return "", ErrNotFound
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	if !r.priorConversation(j.run) || input.Sequence > j.run.Sequence {
		return "", ErrNotFound
	}
	centerEvent, err := j.eventLocked(input.Sequence)
	if err != nil {
		return "", err
	}
	if !centerEvent.Time.Before(r.run.CreatedAt) || centerEvent.Kind == "memory_gate" || centerEvent.Kind == "input_sources" || r.systemText(centerEvent) {
		return "", ErrNotFound
	}
	center, err := json.Marshal(centerEvent)
	if err != nil {
		return "", err
	}
	if input.SHA256 != "" && input.SHA256 != fmt.Sprintf("%x", sha256.Sum256(center)) {
		return "", fmt.Errorf("%w: conversation source digest differs", ErrConflict)
	}
	result := ConversationRead{RunID: input.RunID, SessionID: j.run.SessionID, Records: []ConversationRecord{}}
	start, end := max(1, int(input.Sequence)-input.Before), min(int(j.run.Sequence), int(input.Sequence)+input.After)
	for sequence := start; sequence <= end; sequence++ {
		event, err := j.eventLocked(uint64(sequence))
		if err != nil {
			return "", err
		}
		if !event.Time.Before(r.run.CreatedAt) {
			break
		}
		if forgotten[eventRef{input.RunID, event.Sequence}] || event.Kind == "memory_gate" || event.Kind == "input_sources" || r.systemText(event) {
			continue
		}
		raw, err := json.Marshal(event)
		if err != nil {
			return "", err
		}
		result.Records = append(result.Records, ConversationRecord{event.Sequence, fmt.Sprintf("%x", sha256.Sum256(raw)), raw})
		result.Through = event.Sequence
	}
	data, err := encodeRunTool(result, nil)
	if err == nil && len(data) > 64<<10 {
		return "", fmt.Errorf("%w: original conversation exceeds 64 KiB; reduce neighboring events", ErrContextLimit)
	}
	return data, err
}

func (r runTools) priorConversation(run Run) bool {
	return priorIn(r, run, run.Request.Workspace == r.run.Request.Workspace)
}

func priorIn(r runTools, run Run, folder bool) bool {
	return folder && run.ID != r.run.ID && run.State != Running && !MemoryExtractionRun(run) &&
		run.CreatedAt.Before(r.run.CreatedAt) && (!r.run.Request.AgentClient || run.Request.ClientID == r.run.Request.ClientID)
}

func (r runTools) systemText(event Event) bool {
	return r.run.Request.Loop.Version == 1 && (event.Prefix != nil || event.Checkpoint != nil)
}

func (r runTools) searchConversation(ctx context.Context, query string, limit int) (ConversationSearch, error) {
	return scanConversations(ctx, &r.engine.mu, r.engine.runs, r.engine.Memory.Forgotten, query, limit, r.run.CreatedAt, r.priorConversation, r.engine.config.ConversationIndex)
}

const (
	conversationRanked  = 20
	conversationThreads = 5
)

type ConversationThreads struct {
	ConversationSearch
	Open string `json:"open"`
}

func (r runTools) searchThreads(ctx context.Context, query string, limit int) (ConversationThreads, error) {
	here := r.run.Request.Workspace
	folders, moved := []string{here}, map[string]bool{}
	for _, folder := range MovedFolders(r.engine, ctx, here) {
		folders, moved[folder] = append(folders, folder), true
	}
	movedRuns := map[RunID]bool{}
	result, err := scanConversations(ctx, &r.engine.mu, r.engine.runs, r.engine.Memory.Forgotten, query, conversationRanked, r.run.CreatedAt, func(run Run) bool {
		movedRuns[run.ID] = moved[run.Request.Workspace]
		return run.ParentRunID == "" && run.Depth == 0 && priorIn(r, run, run.Request.Workspace == here || movedRuns[run.ID])
	}, r.engine.config.ConversationIndex)
	if err != nil {
		return ConversationThreads{}, err
	}
	result.Matches = ConversationsBySession(result.Matches, min(limit, conversationThreads))
	titles, err := conversationTitles(r.engine, folders, result.Matches)
	for i := range result.Matches {
		result.Matches[i].Title = titles[result.Matches[i].SessionID]
		result.Matches[i].Moved = movedRuns[result.Matches[i].RunID]
	}
	return ConversationThreads{result, "ctrl+r"}, err
}

func ConversationsBySession(matches []ConversationMatch, limit int) []ConversationMatch {
	seen := map[SessionID]bool{}
	out := []ConversationMatch{}
	for _, match := range matches {
		if len(out) == limit {
			break
		}
		if !seen[match.SessionID] {
			seen[match.SessionID] = true
			out = append(out, match)
		}
	}
	return out
}

func conversationTitles(e *Engine, folders []string, matches []ConversationMatch) (map[SessionID]string, error) {
	titles := map[SessionID]string{}
	if len(matches) == 0 {
		return titles, nil
	}
	label := map[SessionID]SessionLabel{}
	for _, folder := range folders {
		labels, err := e.SessionLabels(folder)
		if err != nil {
			return titles, err
		}
		for _, l := range labels {
			label[l.SessionID] = l
		}
	}
	wanted := map[SessionID]bool{}
	for _, match := range matches {
		wanted[match.SessionID] = true
	}
	for _, run := range e.List() {
		if wanted[run.SessionID] && run.SessionIndex == 1 && run.ParentRunID == "" && run.Depth == 0 {
			title, err := SessionTitle(e, label[run.SessionID], run)
			if titles[run.SessionID] = title; err != nil {
				return titles, err
			}
		}
	}
	return titles, nil
}

func SessionTitle(e *Engine, label SessionLabel, first Run) (string, error) {
	if label.Label != "" || first.ID == "" || first.Request.Loop.Version != 1 && first.Name == "" {
		return label.Label, nil
	}
	_, event, err := e.Event(first.ID, 1)
	if err != nil {
		return "", err
	}
	return FirstRequestTitle(event), nil
}

func MovedFolders(e *Engine, ctx context.Context, workspace string) []string {
	if e.config.ProjectHolds == nil {
		return nil
	}
	type folderRun struct {
		run Run
		j   *journal
	}
	e.mu.Lock()
	var runs []folderRun
	for _, active := range e.runs {
		run, _ := active.journal.state()
		if run.ParentRunID == "" && run.Depth == 0 && run.Request.Workspace != workspace && !MemoryExtractionRun(run) {
			runs = append(runs, folderRun{run, active.journal})
		}
	}
	e.mu.Unlock()
	sort.Slice(runs, func(i, j int) bool {
		if !runs[i].run.CreatedAt.Equal(runs[j].run.CreatedAt) {
			return runs[i].run.CreatedAt.After(runs[j].run.CreatedAt)
		}
		return runs[i].run.ID > runs[j].run.ID
	})
	seen, recorded := map[string]bool{}, []vcs.Recorded{}
	for _, r := range runs {
		if folder := r.run.Request.Workspace; !seen[folder] {
			if place, ok := movedRecord(r.j, folder); ok {
				seen[folder], recorded = true, append(recorded, place)
			}
		}
	}
	if len(recorded) == 0 {
		return nil
	}
	return e.config.ProjectHolds(ctx, workspace, recorded)
}

func movedRecord(j *journal, folder string) (vcs.Recorded, bool) {
	start, err := savedEvent(j, "save_point", math.MaxUint64)
	if err != nil || start.SavePoint == nil || start.SavePoint.Root == "" {
		return vcs.Recorded{}, false
	}
	commit := start.SavePoint.Head
	if end, err := savedEvent(j, "turn_range", math.MaxUint64); err == nil && end.TurnRange != nil && end.TurnRange.End != "" && end.TurnRange.Branch == "" {
		commit = end.TurnRange.End
	}
	place, err := filepath.Rel(start.SavePoint.Root, movedResolve(folder))
	if commit == "" || err != nil || !filepath.IsLocal(place) {
		return vcs.Recorded{}, false
	}
	if place = filepath.ToSlash(place) + "/"; place == "./" {
		place = ""
	}
	return vcs.Recorded{Folder: folder, Prefix: place, Commit: commit}, true
}

func movedResolve(folder string) string {
	for dir, rest := folder, ""; ; {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return folder
		}
		dir, rest = parent, filepath.Join(filepath.Base(dir), rest)
	}
}

func ConversationText(event Event) bool {
	m := event.Message
	if m == nil || event.Purpose != "" {
		return false
	}
	switch event.Kind {
	case "message":
		return m.Role == provider.User || m.Role == provider.Assistant
	case "instruction_applied":
		return m.Role == provider.User && event.TaskMessage == nil
	}
	return false
}

type ConversationQuery struct {
	Workspace string    `json:"workspace"`
	SessionID SessionID `json:"session_id,omitempty"`
	Query     string    `json:"query"`
	Limit     int       `json:"limit,omitempty"`
}

func (e *Engine) SearchConversations(ctx context.Context, query ConversationQuery, visible func(Run) bool) (ConversationSearch, error) {
	return SearchConversations(ctx, e, query, visible, nil)
}

type ConversationIndex func(context.Context, string, int, time.Time, []Run, func(string, uint64) bool) (ConversationSearch, bool)

func SearchConversations(ctx context.Context, e *Engine, query ConversationQuery, visible func(Run) bool, index ConversationIndex) (ConversationSearch, error) {
	if !filepath.IsAbs(query.Workspace) || filepath.Clean(query.Workspace) != query.Workspace ||
		query.SessionID != "" && !safeID.MatchString(string(query.SessionID)) {
		return ConversationSearch{}, errConversationQuery
	}
	return SearchRuns(ctx, e, query.Query, query.Limit, func(run Run) bool {
		return run.Request.Workspace == query.Workspace && (query.SessionID == "" || run.SessionID == query.SessionID) && visible(run)
	}, index)
}

var errConversationQuery = fmt.Errorf("%w: a clean workspace, a bounded query and a limit of 1 to 20 are required", ErrInvalid)

func SearchRuns(ctx context.Context, e *Engine, query string, limit int, eligible func(Run) bool, index ConversationIndex) (ConversationSearch, error) {
	if limit == 0 {
		limit = 12
	}
	if strings.TrimSpace(query) == "" || len(query) > 512 || !utf8.ValidString(query) ||
		strings.ContainsRune(query, 0) || limit < 1 || limit > 20 {
		return ConversationSearch{}, errConversationQuery
	}
	return scanConversations(ctx, &e.mu, e.runs, e.Memory.Forgotten, query, limit, time.Now().UTC(), func(run Run) bool {
		return run.State != Running && eligible(run)
	}, index)
}

type eventRef struct {
	run      RunID
	sequence uint64
}

func forgottenEvents(read func() ([]memory.Source, error)) (map[eventRef]bool, error) {
	sources, err := read()
	if err != nil {
		return nil, err
	}
	forgotten := map[eventRef]bool{}
	for _, source := range sources {
		if source.RunID != "" {
			forgotten[eventRef{RunID(source.RunID), source.Sequence}] = true
		}
	}
	return forgotten, nil
}

func scanConversations(ctx context.Context, mu *sync.Mutex, runs map[RunID]*activeRun, readForgotten func() ([]memory.Source, error),
	query string, limit int, before time.Time,
	eligible func(Run) bool, index ConversationIndex) (ConversationSearch, error) {
	forgotten, err := forgottenEvents(readForgotten)
	if err != nil {
		return ConversationSearch{}, err
	}
	type source struct {
		run Run
		j   *journal
	}
	mu.Lock()
	all := []source{}
	for _, active := range runs {
		j := active.journal
		j.mu.Lock()
		run := j.run
		j.mu.Unlock()
		all = append(all, source{run, j})
	}
	mu.Unlock()
	sources := []source{}
	for _, candidate := range all {
		if eligible(candidate.run) && !MemoryExtractionRun(candidate.run) {
			sources = append(sources, candidate)
		}
	}
	sort.Slice(sources, func(i, j int) bool {
		if !sources[i].run.CreatedAt.Equal(sources[j].run.CreatedAt) {
			return sources[i].run.CreatedAt.After(sources[j].run.CreatedAt)
		}
		return sources[i].run.ID < sources[j].run.ID
	})
	if index != nil {
		runs := make([]Run, len(sources))
		for i, s := range sources {
			runs[i] = s.run
		}
		if result, ok := index(ctx, query, limit, before, runs, func(id string, seq uint64) bool {
			return forgotten[eventRef{RunID(id), seq}]
		}); ok {
			return result, nil
		}
	}
	result := ConversationSearch{Matches: []ConversationMatch{}, Complete: len(sources) <= recall.MaxRuns}
	var matches []recall.Hit[ConversationMatch]
	ranking := recall.NewQuery(query)
	scannedBytes := 0
	for _, source := range sources[:min(recall.MaxRuns, len(sources))] {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		source.j.mu.Lock()
		for sequence := source.j.run.Sequence; sequence > 0; sequence-- {
			if result.Scanned >= recall.MaxEvents || scannedBytes >= recall.MaxBytes {
				result.Complete = false
				break
			}
			event, err := source.j.eventLocked(sequence)
			if err != nil {
				source.j.mu.Unlock()
				return result, err
			}
			result.Scanned++
			if !event.Time.Before(before) || forgotten[eventRef{source.run.ID, event.Sequence}] || !ConversationText(event) {
				continue
			}
			content := event.Message.Content
			scannedBytes += len(content)
			if scannedBytes > recall.MaxBytes {
				result.Complete = false
				break
			}
			score := ranking.Score(strings.ToLower(content))
			if score == 0 {
				continue
			}
			raw, err := json.Marshal(event)
			if err != nil {
				source.j.mu.Unlock()
				return result, err
			}
			excerpt, truncated := recall.Excerpt(content)
			match := ConversationMatch{RunID: source.run.ID, SessionID: source.run.SessionID, State: source.run.State,
				Sequence: event.Sequence, Time: event.Time, Role: event.Message.Role, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)),
				Excerpt: excerpt, Truncated: truncated}
			matches = append(matches, match.Ranked(score))
		}
		source.j.mu.Unlock()
		if result.Scanned >= recall.MaxEvents || scannedBytes >= recall.MaxBytes {
			result.Complete = false
			break
		}
	}
	result.Matches = recall.Top(matches, limit)
	return result, nil
}
