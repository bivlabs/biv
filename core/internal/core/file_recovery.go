package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/vcs"
)

var evidenceFileDefinition = provider.Tool{
	Name:        "read_evidence_file",
	Description: "Read exact retained bytes from this goal's original fixed Work baseline, or this ordinary run's own baseline. No arbitrary source run and no live-content fallback. Returns source_ref, a raw-byte page, and separately labeled current_target.exists/sha256. Use the current hash with append_file; restore_baseline:true restores the retained original and appends only your new text atomically. A hash-only or missing source is unavailable, never reconstructed.",
	Parameters:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"offset_bytes":{"type":"integer","minimum":0},"limit_bytes":{"type":"integer","minimum":1,"maximum":65536}},"required":["path"],"additionalProperties":false}`),
}

func (r runTools) baselineFile(ctx context.Context, path string) ([]byte, json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if !filepath.IsLocal(path) || filepath.Clean(path) != path || path == "." ||
		!utf8.ValidString(path) || strings.ContainsRune(path, 0) {
		return nil, nil, ErrInvalid
	}
	e := r.engine
	e.mu.Lock()
	if err := e.checkWorkspaceAvailableLocked(r.run.Request.Workspace); err != nil {
		e.mu.Unlock()
		return nil, nil, err
	}
	var source Run
	var j *journal
	var err error
	if r.run.Request.Goal != nil {
		source, j, err = firstGoalBuildLocked(e.goals[r.run.Request.Goal.ID], e.runs, e.graphs, e.quarantinedRunLocked, r.run.Request)
	} else if active := e.runs[r.run.ID]; active != nil {
		source, _ = active.journal.state()
		j = active.journal
	}
	if e.quarantinedRunLocked(source.ID) {
		err = ErrQuarantined
	}
	e.mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	if j == nil || source.Request.Workspace != r.run.Request.Workspace {
		return nil, nil, fmt.Errorf("%w: content_not_retained: no fixed baseline in this workspace", ErrNotFound)
	}
	j.mu.Lock()
	if j.index.outputRedacted {
		j.mu.Unlock()
		return nil, nil, fmt.Errorf("%w: baseline was redacted", ErrConflict)
	}
	sequence := j.index.baseline
	var event Event
	if sequence != 0 {
		event, err = j.eventLocked(sequence)
	}
	j.mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	if sequence == 0 || event.Kind != "workspace_baseline" || event.Workspace == nil || !event.Workspace.Complete {
		return nil, nil, fmt.Errorf("%w: content_not_retained: no complete fixed baseline", ErrNotFound)
	}
	if ref := event.WorkspaceOrigin; ref != nil {
		e.mu.Lock()
		active := e.runs[ref.RunID]
		if e.quarantinedRunLocked(ref.RunID) {
			err = ErrQuarantined
		} else if active == nil {
			err = ErrNotFound
		}
		e.mu.Unlock()
		if err != nil {
			return nil, nil, err
		}
		original := active.journal
		original.mu.Lock()
		from := original.run
		var prior Event
		if original.index.outputRedacted {
			err = fmt.Errorf("%w: original baseline was redacted", ErrConflict)
		} else {
			prior, err = original.eventLocked(ref.Sequence)
		}
		original.mu.Unlock()
		if err != nil {
			return nil, nil, err
		}
		if from.Request.Workspace != source.Request.Workspace ||
			from.Request.Goal == nil || source.Request.Goal == nil || from.Request.Goal.ID != source.Request.Goal.ID ||
			!reflect.DeepEqual(from.Request.Intent, source.Request.Intent) ||
			prior.Kind != "workspace_baseline" || prior.WorkspaceOrigin != nil || !reflect.DeepEqual(prior.Workspace, event.Workspace) {
			return nil, nil, fmt.Errorf("%w: baseline origin does not match its admitted source", ErrConflict)
		}
		event = prior
	}
	for _, entry := range event.Workspace.Entries {
		if entry.Path != path {
			continue
		}
		if entry.Kind != "file" || entry.ContentState == "hash_only" || entry.Size != int64(len(entry.Content)) ||
			entry.Size > 1<<20 || fmt.Sprintf("%x", sha256.Sum256(entry.Content)) != entry.SHA256 {
			return nil, nil, fmt.Errorf("%w: content_not_retained: baseline has no complete original bytes for %s", ErrNotFound, path)
		}
		ref, err := json.Marshal(struct {
			RunID    RunID  `json:"run_id"`
			Sequence uint64 `json:"sequence"`
			SHA256   string `json:"sha256"`
			Plan     string `json:"plan_sha256,omitempty"`
		}{event.RunID, event.Sequence, entry.SHA256, event.Workspace.PlanSHA256})
		return bytes.Clone(entry.Content), ref, err
	}
	return nil, nil, fmt.Errorf("%w: content_not_retained: file is outside retained baseline detail", ErrNotFound)
}

func (r runTools) readEvidenceFile(ctx context.Context, call provider.ToolCall) (string, error) {
	input := struct {
		Path   string `json:"path"`
		Offset int    `json:"offset_bytes"`
		Limit  int    `json:"limit_bytes"`
	}{Limit: 64 << 10}
	if err := decodeToolCall(call, &input); err != nil {
		return "", err
	}
	if input.Offset < 0 || input.Limit < 1 || input.Limit > 64<<10 {
		return "", ErrInvalid
	}
	data, ref, err := r.baselineFile(ctx, input.Path)
	if err != nil {
		return "", err
	}
	if input.Offset > len(data) {
		return "", fmt.Errorf("%w: offset is beyond the retained source", ErrInvalid)
	}
	exists, current, err := r.engine.workspaceTools(r.run.Request.Workspace).FileVersion(ctx, input.Path)
	if err != nil {
		return "", fmt.Errorf("observe current restoration target: %w", err)
	}
	end := min(len(data), input.Offset+input.Limit)
	page := data[input.Offset:end]
	var text *string
	if utf8.Valid(page) {
		value := string(page)
		text = &value
	}
	return encodeRunTool(struct {
		Path    string          `json:"path"`
		Source  json.RawMessage `json:"source_ref"`
		Size    int             `json:"size"`
		Offset  int             `json:"offset_bytes"`
		Data    string          `json:"data_base64"`
		Text    *string         `json:"text,omitempty"`
		Next    int             `json:"next_offset_bytes"`
		EOF     bool            `json:"eof"`
		Current struct {
			Exists bool   `json:"exists"`
			SHA256 string `json:"sha256,omitempty"`
		} `json:"current_target"`
	}{input.Path, ref, len(data), input.Offset, base64.StdEncoding.EncodeToString(page), text, end, end == len(data), struct {
		Exists bool   `json:"exists"`
		SHA256 string `json:"sha256,omitempty"`
	}{exists, current}}, nil)
}

type FileWriteEvidence struct {
	ToolCallID      string          `json:"tool_call_id"`
	Path            string          `json:"path"`
	StartedSequence uint64          `json:"started_sequence,omitempty"`
	Before          *evidence.Entry `json:"before"`
	After           *evidence.Entry `json:"after,omitempty"`
	Outcome         string          `json:"outcome,omitempty"`
	Error           string          `json:"error,omitempty"`
}

func (e *Engine) observeFileWrites(ctx context.Context, j *journal, run Run, executor *tools.Executor, requireProof bool) {
	if loopTree(e, run) && e.config.Directory != "" {
		executor.CreationDir = filepath.Join(e.config.Directory, "file-creations")
	}
	executor.FileStarted = func(root *os.Root, callID, path, expected string) (tools.FileWriteHooks, error) {
		identity, err := root.Stat(".")
		if err != nil {
			return tools.FileWriteHooks{}, err
		}
		observe := func(ctx context.Context) (*evidence.Entry, error) {
			current, err := os.Stat(executor.Workspace)
			if err != nil || !os.SameFile(identity, current) {
				return nil, errors.Join(fmt.Errorf("%w: workspace identity changed", ErrConflict), err)
			}
			info, err := root.Lstat(path)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			if err == nil && !info.Mode().IsRegular() {
				return nil, fmt.Errorf("%w: file evidence requires a regular target, not a link or directory", ErrInvalid)
			}
			scope := evidence.Scope{Paths: []string{path}, GraphPlan: &evidence.GraphPlan{RequiredInputs: []string{path}}}
			observation, observedRoot, err := evidence.CaptureBound(ctx, executor.Workspace, scope,
				filepath.Join(e.config.Directory, "evidence-manifests"))
			if err != nil {
				return nil, err
			}
			if !observedRoot.Matches(identity) {
				return nil, fmt.Errorf("%w: file evidence belongs to a different opened workspace", ErrConflict)
			}
			if !observation.Complete || len(observation.Entries) != 1 || observation.Entries[0].Path != path {
				return nil, fmt.Errorf("%w: target observation is incomplete: %v", ErrConflict, observation.Problems)
			}
			entry := observation.Entries[0]
			if entry.Kind == "missing" {
				return nil, nil
			}
			if entry.Kind != "file" {
				return nil, fmt.Errorf("%w: target is not a regular file", ErrConflict)
			}
			return &entry, nil
		}
		before, err := observe(ctx)
		if err != nil {
			if requireProof || ctx.Err() != nil {
				return tools.FileWriteHooks{}, err
			}
			start := FileWriteEvidence{ToolCallID: callID, Path: path, Outcome: "unknown", Error: boundedAdmissionText(err.Error())}
			j.mu.Lock()
			event, persistErr := j.appendReservedLocked(Event{Kind: "file_write_unobserved", File: &start}, 64<<10)
			j.mu.Unlock()
			if persistErr != nil {
				return tools.FileWriteHooks{}, persistErr
			}
			return tools.FileWriteHooks{Check: ctx.Err, Finish: func(replaced bool, writeErr error) error {
				finish := FileWriteEvidence{ToolCallID: callID, Path: path, StartedSequence: event.Sequence,
					Outcome: "unknown", Error: boundedAdmissionText(errors.Join(err, writeErr).Error())}
				if !replaced {
					finish.Outcome = "not_applied"
				}
				return j.append(Event{Kind: "file_write_unobserved", File: &finish})
			}}, nil
		}
		var missingParents []string
		for parent := filepath.Dir(path); parent != "." && parent != string(filepath.Separator); parent = filepath.Dir(parent) {
			if _, err := root.Lstat(parent); errors.Is(err, os.ErrNotExist) {
				missingParents = append(missingParents, parent)
			} else if err != nil {
				return tools.FileWriteHooks{}, err
			}
		}
		start := FileWriteEvidence{ToolCallID: callID, Path: path, Before: before}
		j.mu.Lock()
		started, err := j.appendReservedLocked(Event{Kind: "file_write_started", File: &start}, 64<<10)
		j.mu.Unlock()
		if err != nil {
			return tools.FileWriteHooks{}, err
		}
		return tools.FileWriteHooks{
			Check: func() error {
				current, err := observe(ctx)
				if err != nil {
					return err
				}
				if !reflect.DeepEqual(before, current) {
					return fmt.Errorf("%w: stale_source: target changed before replacement", ErrConflict)
				}
				return nil
			},
			Finish: func(replaced bool, writeErr error) error {
				after, observeErr := observe(context.WithoutCancel(ctx))
				finish := FileWriteEvidence{ToolCallID: callID, Path: path,
					StartedSequence: started.Sequence, Before: before, After: after, Outcome: "not_applied"}
				if replaced {
					finish.Outcome = "unknown"
					if writeErr == nil && observeErr == nil && after != nil && after.SHA256 == expected {
						finish.Outcome = "applied"
					} else if observeErr == nil && writeErr == nil {
						observeErr = fmt.Errorf("%w: file effect is unknown: observed target differs from the replacement", ErrConflict)
					}
				} else {
					for _, parent := range missingParents {
						if _, parentErr := root.Lstat(parent); !errors.Is(parentErr, os.ErrNotExist) {
							finish.Outcome = "unknown"
							writeErr = errors.Join(writeErr, fmt.Errorf("%w: parent directory effects remain unconfirmed", ErrConflict), parentErr)
							break
						}
					}
				}
				if cause := errors.Join(writeErr, observeErr); cause != nil {
					finish.Error = cause.Error()
				}
				event := Event{Kind: "file_write_finished", File: &finish}
				j.mu.Lock()
				defer j.mu.Unlock()
				return errors.Join(observeErr, appendLoopEventLocked(j, event))
			},
		}, nil
	}
}

const keptNotice = "When this turn ends, the files in files move onto this new branch, and the folder, its current branch and staged changes return to how they were. " +
	"Files written after this call go to the branch too. Files in left_out changed another way, such as by a command: they stay in the folder and are not on the branch."

func keepOnBranch(ctx context.Context, r runTools, call provider.ToolCall) (string, error) {
	var args struct {
		Name string `json:"name"`
	}
	if err := decodeToolCall(call, &args); err != nil {
		return "", err
	}
	j, err := r.activeJournal()
	if err != nil {
		return "", err
	}
	start, err := savedEvent(j, "save_point", math.MaxUint64)
	if err != nil {
		return "", err
	}
	kept, err := savedEvent(j, "branch_kept", math.MaxUint64)
	if err != nil {
		return "", err
	}
	p, keep := start.SavePoint, r.engine.config.TurnKeep
	switch {
	case kept.SavePoint != nil:
		return "", fmt.Errorf("%w: this turn's changes already go to %s", ErrConflict, kept.SavePoint.Keep)
	case keep == nil || p == nil || p.Notice != "" || p.Root == "":
		return "", fmt.Errorf("%w: this turn has no save point to keep on a branch", ErrConflict)
	}
	_, written, err := turnSaveInputs(ctx, []*journal{j})
	if err != nil {
		return "", err
	}
	bounded, cancel := context.WithTimeout(ctx, turnSaveTimeout)
	defer cancel()
	reserved, err := keep(bounded, r.run, *p, args.Name, written)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrConflict, err)
	}
	point := *p
	point.Keep = reserved.Branch
	return encodeRunTool(struct {
		vcs.Kept
		Notice string `json:"notice"`
	}{reserved, keptNotice}, j.append(Event{Kind: "branch_kept", SavePoint: &point}))
}

func keptWork(ctx context.Context, r runTools, call provider.ToolCall) (string, error) {
	switch call.Name {
	case "combine_work":
		return combineWork(ctx, r, call)
	case "pick_trial":
		return pickTrial(ctx, r, call)
	}
	return keepOnBranch(ctx, r, call)
}

func combineWork(ctx context.Context, r runTools, call provider.ToolCall) (string, error) {
	var args struct {
		Branches []string `json:"branches"`
	}
	if err := decodeToolCall(call, &args); err != nil {
		return "", err
	}
	j, err := r.activeJournal()
	if err != nil {
		return "", err
	}
	start, err := savedEvent(j, "save_point", math.MaxUint64)
	if err != nil {
		return "", err
	}
	p, combine := start.SavePoint, r.engine.config.TurnCombine
	if combine == nil || p == nil || p.Notice != "" || p.Root == "" {
		return "", fmt.Errorf("%w: this turn has no save point to combine into", ErrConflict)
	}
	kept, busy, err := keptBranches(ctx, r, *p)
	if err != nil {
		return "", err
	}
	for _, b := range args.Branches {
		switch {
		case busy[b]:
			return "", fmt.Errorf("%w: the helper working on %s has not finished", ErrConflict, b)
		case !kept[b]:
			return "", fmt.Errorf("%w: %s is not a branch kept in this conversation", ErrConflict, b)
		}
	}
	out, err := combineKept(ctx, r, j, *p, args.Branches)
	if err != nil {
		return "", err
	}
	return encodeRunTool(out, nil)
}

func combineKept(ctx context.Context, r runTools, j *journal, p SavePoint, branches []string) (vcs.Combined, error) {
	bounded, cancel := context.WithTimeout(ctx, turnSaveTimeout)
	defer cancel()
	out, err := r.engine.config.TurnCombine(bounded, r.run, p, branches)
	if err != nil {
		return out, fmt.Errorf("%w: %v", ErrConflict, err)
	}
	conflicts := slices.Clone(out.Folder)
	for _, c := range out.Conflicted {
		conflicts = append(conflicts, c.Files...)
	}
	slices.Sort(conflicts)
	receipt := TurnUndo{Target: r.run.ID, Commit: out.Commit, Files: out.Files, Conflicts: slices.Compact(conflicts),
		Notice: out.Notice, Reason: out.Reason, Branches: out.Combined}
	return out, j.append(Event{Kind: "work_combined", TurnUndo: &receipt})
}

type branchSet map[string]bool

func keptOn(span TurnRange) []string {
	var branches []string
	if span.Branch != "" {
		branches = append(branches, span.Branch)
	}
	for _, k := range span.Copies {
		if k.Branch != "" {
			branches = append(branches, k.Branch)
		}
	}
	return branches
}

func (s branchSet) of(span TurnRange) []string {
	var in []string
	for _, b := range keptOn(span) {
		if s[b] {
			in = append(in, b)
		}
	}
	return in
}

func keptBranches(ctx context.Context, r runTools, p SavePoint) (kept, busy branchSet, err error) {
	kept, busy = branchSet{}, branchSet{}
	r.engine.mu.Lock()
	prior, err := historyEventsLocked(r.engine.runs, &r.engine.recovery, r.run)
	var helpers []*journal
	for _, active := range r.engine.runs {
		if run, _ := active.journal.state(); run.RootRunID == r.run.ID && copiedRun(run) {
			helpers = append(helpers, active.journal)
		}
	}
	r.engine.mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	for _, h := range prior {
		if !ownTurn(r, h.run) {
			continue
		}
		end, err := savedEvent(h.journal, "turn_range", h.through)
		if err != nil {
			return nil, nil, err
		}
		if end.TurnRange != nil {
			for _, b := range keptOn(*end.TurnRange) {
				kept[b] = true
			}
		}
	}
	for _, j := range helpers {
		c, err := workingCopyOf(j)
		if err != nil || c == nil {
			if err != nil {
				return nil, nil, err
			}
			continue
		}
		helper, _ := j.state()
		if helper.State == Running {
			busy[c.Branch] = true
			continue
		}
		bounded, cancel := context.WithTimeout(ctx, turnSaveTimeout)
		k, err := r.engine.config.CopyEnd(bounded, r.run, p, *c, helper.TaskRequest.Prompt)
		cancel()
		if err != nil {
			return nil, nil, err
		}
		if k.Branch != "" {
			kept[k.Branch] = true
		}
	}
	return kept, busy, nil
}

func combinedBranches(ctx context.Context, prior []historyRun, current *journal) (branchSet, error) {
	byTurn := map[RunID][]string{}
	scan := func(j *journal, through uint64) error {
		j.mu.Lock()
		defer j.mu.Unlock()
		return j.scanLocked(0, min(through, j.run.Sequence), func(ev Event) error {
			switch u := ev.TurnUndo; {
			case u == nil || u.Commit == "":
			case ev.Kind == "work_combined":
				byTurn[u.Target] = append(byTurn[u.Target], u.Branches...)
			case ev.Kind == "turn_undo":
				delete(byTurn, u.Target)
			}
			return ctx.Err()
		})
	}
	for _, h := range prior {
		if err := scan(h.journal, h.through); err != nil {
			return nil, err
		}
	}
	if err := scan(current, math.MaxUint64); err != nil {
		return nil, err
	}
	set := branchSet{}
	for _, branches := range byTurn {
		for _, b := range branches {
			set[b] = true
		}
	}
	return set, nil
}
