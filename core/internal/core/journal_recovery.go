package core

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

var (
	errSourceRemoved    = errors.New("the source is in a removed conversation")
	errNoteSteppedAside = errors.New("the note stood only on removed conversations")
	ErrConversationBusy = errors.New("the conversation has work going on")
)

type ConversationRemover interface {
	RemoveConversation(ctx context.Context, run Run, callID string, args runtools.RemoveConversationArgs) (runtools.RemoveConversationResult, error)
	OfferedTitle(run Run, conversation string) string
}

func conversationRemoval(c ConversationRemover, run Run) runtools.ConversationRemoval {
	return runtools.ConversationRemoval{
		Run: func(ctx context.Context, callID string, args runtools.RemoveConversationArgs) (runtools.RemoveConversationResult, error) {
			return c.RemoveConversation(ctx, run, callID, args)
		},
		Title: func(conversation string) string { return c.OfferedTitle(run, conversation) },
	}
}

type DetachedRun struct {
	ID        RunID  `json:"id"`
	File      string `json:"file"`
	RequestID string `json:"request_id"`
}

func DetachConversation(e *Engine, session SessionID) (runs []DetachedRun, aside int, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, 0, ErrClosed
	}
	members := conversationRunsLocked(e.runs, session)
	if len(members) == 0 {
		return nil, 0, ErrNotFound
	}
	for id, active := range members {
		run, _ := active.journal.state()
		if run.State == Running || len(e.recoveryDependentsLocked(id)) > 0 {
			return nil, 0, ErrConversationBusy
		}
		if q := e.queues[queueName(QueueKey{Workspace: run.Request.Workspace, SessionID: session})]; q != nil {
			for _, item := range q.items {
				if slices.Contains([]string{"waiting", "submitting", "admitted", "running"}, item.State) {
					return nil, 0, ErrConversationBusy
				}
			}
		}
	}
	removed := func(id RunID) bool { _, ok := e.removed[id]; return ok }
	before, err := notesOnLocked(e, removed)
	if err != nil {
		return nil, 0, err
	}
	if e.removed == nil {
		e.removed = map[RunID]bool{}
	}
	var closeErr error
	e.removalChanged = e.now()
	for id, active := range members {
		run, _ := active.journal.state()
		closeErr = errors.Join(closeErr, active.journal.close())
		delete(e.runs, id)
		delete(e.requests, run.Request.RequestID)
		e.removed[id] = false
		runs = append(runs, DetachedRun{ID: id, File: filepath.Join("runs", string(id)+".jsonl"), RequestID: run.Request.RequestID})
	}
	slices.SortFunc(runs, func(a, b DetachedRun) int { return strings.Compare(string(a.ID), string(b.ID)) })
	after, err := notesOnLocked(e, removed)
	return runs, len(after) - len(before), errors.Join(closeErr, err)
}

func conversationRunsLocked(runs map[RunID]*activeRun, session SessionID) map[RunID]*activeRun {
	members := map[RunID]*activeRun{}
	for grew := true; grew; {
		grew = false
		for id, active := range runs {
			if members[id] != nil {
				continue
			}
			if run, _ := active.journal.state(); run.SessionID == session || run.ParentRunID != "" && members[run.ParentRunID] != nil {
				members[id], grew = active, true
			}
		}
	}
	return members
}

func AttachConversation(e *Engine, paths []string) (back int, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return 0, ErrClosed
	}
	removed := func(id RunID) bool { _, ok := e.removed[id]; return ok }
	before, err := notesOnLocked(e, removed)
	if err != nil {
		return 0, err
	}
	var attached []*journal
	fail := func(err error) (int, error) {
		for _, j := range attached {
			delete(e.runs, j.run.ID)
			delete(e.requests, j.run.Request.RequestID)
			e.removed[j.run.ID] = false
			err = errors.Join(err, j.close())
		}
		return 0, err
	}
	for _, path := range paths {
		j, err := openRunJournal(path)
		if err != nil {
			return fail(err)
		}
		if j == nil {
			continue
		}
		if _, taken := e.requests[j.run.Request.RequestID]; taken || e.runs[j.run.ID] != nil {
			return fail(errors.Join(ErrConflict, j.close()))
		}
		e.runs[j.run.ID] = &activeRun{journal: j}
		e.requests[j.run.Request.RequestID] = j.run.ID
		j.setCommitFeeds(e.config.Commits)
		delete(e.removed, j.run.ID)
		attached = append(attached, j)
	}
	e.removalChanged = e.now()
	after, err := notesOnLocked(e, removed)
	if err != nil {
		return fail(err)
	}
	return len(before) - len(after), nil
}

func DeleteConversationNotes(ctx context.Context, e *Engine, runs []RunID, requestID string) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return 0, ErrClosed
	}
	if e.removed == nil {
		e.removed = map[RunID]bool{}
	}
	for _, id := range runs {
		e.removed[id] = true
	}
	keys, err := notesOnLocked(e, func(id RunID) bool { return e.removed[id] })
	if err != nil {
		return 0, err
	}
	for n, key := range keys {
		digest := sha256.Sum256([]byte(key.Scope + "\x00" + key.Workspace + "\x00" + key.ID))
		if _, err := e.Memory.Erase(ctx, memory.EraseRequest{Keys: []memory.Key{key}, Origin: memory.Origin{Kind: "owner"},
			RequestID: requestID + "-" + hex.EncodeToString(digest[:8])}); err != nil {
			return n, err
		}
	}
	return len(keys), nil
}

func notesOnLocked(e *Engine, in func(RunID) bool) ([]memory.Key, error) {
	records, err := e.Memory.Records()
	if err != nil {
		return nil, err
	}
	seen := map[memory.Key]bool{}
	var keys []memory.Key
	for _, record := range records {
		key := record.Change.Key
		if record.Control != nil || record.Applicability != nil || seen[key] {
			continue
		}
		seen[key] = true
		entry, err := e.Memory.Get(key)
		if err != nil {
			return nil, err
		}
		if !entry.Erased && standsOnlyOn(entry.Metadata, in) {
			keys = append(keys, key)
		}
	}
	return keys, nil
}

func standsOnlyOn(meta *memory.Metadata, in func(RunID) bool) bool {
	if meta == nil || len(meta.Sources) == 0 {
		return false
	}
	for _, source := range meta.Sources {
		if source.RunID == "" || !in(RunID(source.RunID)) {
			return false
		}
	}
	return true
}

func openRunJournal(path string) (*journal, error) {
	if err := inspectRunAdmission(path); err != nil {
		return nil, err
	}
	j, err := openJournal(path)
	if err != nil {
		return nil, err
	}
	if j.run.ID == "" {
		if err := errors.Join(j.close(), os.Remove(path)); err != nil {
			return nil, fmt.Errorf("discard uncommitted run journal: %w", err)
		}
		return nil, nil
	}
	if filepath.Base(path) != string(j.run.ID)+".jsonl" {
		return nil, errors.Join(fmt.Errorf("%w: journal ID does not match its filename", ErrInvalid), j.close())
	}
	return j, nil
}

func runJournalProblem(path string) recordlog.Problem {
	return recordlog.Problem{Kind: "run", ID: strings.TrimSuffix(filepath.Base(path), ".jsonl"),
		File: filepath.Join("runs", filepath.Base(path))}
}

func runAdmissionProblem(path string, event Event) recordlog.Problem {
	problem := runJournalProblem(path)
	if event.Sequence != 1 || event.Run == nil {
		return problem
	}
	run := event.Run
	if string(run.ID) != problem.ID || event.RunID != "" && event.RunID != run.ID ||
		!safeID.MatchString(string(run.ID)) ||
		!safeID.MatchString(run.Request.RequestID) || !filepath.IsAbs(run.Request.Workspace) {
		return problem
	}
	problem.Attributed = true
	problem.Workspace, problem.RequestID = run.Request.Workspace, run.Request.RequestID
	problem.SessionID = string(run.SessionID)
	return problem
}

func corruptRun(problem recordlog.Problem, sequence uint64, code string, cause error) error {
	problem.Sequence, problem.Code = sequence, code
	return &recordlog.Corruption{Problem: problem, Cause: cause}
}

func inspectRunAdmission(path string) (err error) {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: run journal is not a regular file: %s", os.ErrInvalid, filepath.Base(path))
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	line, readErr := bufio.NewReader(file).ReadBytes('\n')
	if errors.Is(readErr, io.EOF) {
		return nil
	}
	if readErr != nil {
		return readErr
	}
	var event Event
	if err := json.Unmarshal(line, &event); err != nil {
		return corruptRun(runJournalProblem(path), 1, "invalid_json", err)
	}
	if event.Sequence != 1 {
		return corruptRun(runJournalProblem(path), 1, "sequence_gap", ErrInvalid)
	}
	if !runAdmissionProblem(path, event).Attributed {
		code := "admission_missing"
		if event.Run != nil {
			code = "identity_mismatch"
		}
		return corruptRun(runJournalProblem(path), 1, code, ErrInvalid)
	}
	return nil
}
