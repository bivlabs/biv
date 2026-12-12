package core

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

type RecoveryRelease struct {
	Version      int       `json:"v"`
	RequestID    string    `json:"request_id"`
	Kind         string    `json:"kind"`
	ID           string    `json:"id"`
	File         string    `json:"file"`
	Preserved    string    `json:"preserved"`
	SHA256       string    `json:"sha256"`
	Bytes        int64     `json:"bytes"`
	Workspace    string    `json:"workspace"`
	RunRequestID string    `json:"run_request_id,omitempty"`
	SessionID    string    `json:"session_id,omitempty"`
	OwnerRunID   string    `json:"owner_run_id,omitempty"`
	ReleasedAt   time.Time `json:"released_at"`
	Owner        string    `json:"owner"`
}

type ReleaseState struct {
	PreservedMissing bool   `json:"preserved_missing,omitempty"`
	Reappeared       string `json:"reappeared,omitempty"`
}

func releaseKey(kind, id string) string { return kind + ":" + id }

type releaseRegistry struct {
	directory string
	file      *os.File
	log       *recordlog.Log
	releases  map[string]*RecoveryRelease
	requests  map[string]*RecoveryRelease
	states    map[string]*ReleaseState
}

func (r *RecoveryRelease) validate() error {
	if r.Version != 1 || !safeID.MatchString(r.RequestID) || r.Kind != "run" && r.Kind != "process" ||
		r.ID == "" || !filepath.IsLocal(r.File) || !filepath.IsLocal(r.Preserved) || len(r.SHA256) != 64 || r.Bytes < 0 {
		return fmt.Errorf("%w: invalid recovery release record", ErrInvalid)
	}
	return nil
}

func openReleases(directory string) (*releaseRegistry, error) {
	path := filepath.Join(directory, "recovery", "releases.jsonl")
	r := &releaseRegistry{directory: directory, releases: map[string]*RecoveryRelease{},
		requests: map[string]*RecoveryRelease{}, states: map[string]*ReleaseState{}}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("open recovery release registry %s: %w", path, err)
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open recovery release registry %s: %w", path, err)
	}
	log, err := recordlog.Open(file, func(_ uint64, raw []byte) error {
		var release RecoveryRelease
		if err := json.Unmarshal(raw, &release); err != nil {
			return err
		}
		if err := release.validate(); err != nil {
			return err
		}
		key := releaseKey(release.Kind, release.ID)
		if r.releases[key] != nil || r.requests[release.RequestID] != nil {
			return fmt.Errorf("%w: duplicate recovery release", ErrInvalid)
		}
		r.releases[key], r.requests[release.RequestID] = &release, &release
		return nil
	})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("recovery release registry %s is damaged beyond its last line; "+
			"stop the engine, keep a copy of the file and repair or remove the damaged record: %w", path, err), file.Close())
	}
	r.file, r.log = file, log
	for key, release := range r.releases {
		state, err := r.settle(release)
		if err != nil {
			return nil, errors.Join(err, file.Close())
		}
		if state != (ReleaseState{}) {
			r.states[key] = &state
		}
	}
	return r, nil
}

func (r *releaseRegistry) settle(release *RecoveryRelease) (ReleaseState, error) {
	original, preserved := filepath.Join(r.directory, release.File), filepath.Join(r.directory, release.Preserved)
	_, originalErr := os.Lstat(original)
	_, preservedErr := os.Lstat(preserved)
	switch {
	case originalErr == nil && errors.Is(preservedErr, os.ErrNotExist):
		return ReleaseState{}, movePreserved(original, preserved)
	case originalErr == nil:
		return ReleaseState{Reappeared: release.File}, nil
	case errors.Is(preservedErr, os.ErrNotExist):
		return ReleaseState{PreservedMissing: true}, nil
	case preservedErr != nil:
		return ReleaseState{}, fmt.Errorf("inspect preserved record %s: %w", preserved, preservedErr)
	}
	return ReleaseState{}, nil
}

func movePreserved(original, preserved string) error {
	if err := os.MkdirAll(filepath.Dir(preserved), 0o700); err != nil {
		return err
	}
	if err := os.Rename(original, preserved); err != nil {
		return fmt.Errorf("preserve released record: %w", err)
	}
	return errors.Join(syncDirectory(filepath.Dir(original)), syncDirectory(filepath.Dir(preserved)))
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}

func fileDigest(path string) (int64, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, file)
	if err != nil {
		return 0, "", err
	}
	return size, fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func (r *releaseRegistry) append(release *RecoveryRelease) error {
	raw, err := json.Marshal(release)
	if err != nil {
		return err
	}
	if err := r.log.Append(raw); err != nil {
		return err
	}
	if err := syncDirectory(filepath.Dir(r.file.Name())); err != nil {
		return err
	}
	key := releaseKey(release.Kind, release.ID)
	r.releases[key], r.requests[release.RequestID] = release, release
	return nil
}

func (r *releaseRegistry) problems(kind string) []recordlog.Problem {
	var problems []recordlog.Problem
	for _, release := range r.releases {
		if release.Kind == kind {
			problems = append(problems, recordlog.Problem{Kind: kind, ID: release.ID, File: release.File, Attributed: true,
				Workspace: release.Workspace, RequestID: release.RunRequestID, OwnerRunID: release.OwnerRunID, SessionID: release.SessionID})
		}
	}
	return problems
}

func (r *releaseRegistry) close() error {
	if r == nil || r.file == nil {
		return nil
	}
	return r.file.Close()
}

type RecoveryReleaseRequest struct {
	RequestID  string      `json:"request_id"`
	Workspace  string      `json:"workspace"`
	Kind       string      `json:"kind"`
	ID         string      `json:"id"`
	OwnerInput *OwnerInput `json:"owner_input,omitempty"`
}

type RecoveryReleaseResult struct {
	Release RecoveryRelease `json:"release"`
	Held    bool            `json:"held"`
}

type RecoveryDependent struct {
	Kind      string    `json:"kind"`
	ID        string    `json:"id"`
	Action    string    `json:"action"`
	Revision  uint64    `json:"revision"`
	Workspace string    `json:"workspace,omitempty"`
	SessionID SessionID `json:"session_id,omitempty"`
	Label     string    `json:"label,omitempty"`
}

type RecoveryReleaseError struct {
	Code      string
	Message   string
	BlockedBy []RecoveryDependent
	Release   *RecoveryRelease
}

func (e *RecoveryReleaseError) Error() string { return e.Message }

func firstLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if runes := []rune(line); len(runes) > 120 {
		return string(runes[:120])
	}
	return line
}

func (e *Engine) recoveryDependentsLocked(run RunID) []RecoveryDependent {
	var dependents []RecoveryDependent
	for _, journal := range e.goals {
		goal := journal.goal
		if goal.State == GoalComplete || goal.State == GoalStopped {
			continue
		}
		if goal.UncertainRun == run || goal.Operation != nil && goal.Operation.RunID == run {
			dependents = append(dependents, RecoveryDependent{Kind: "goal", ID: goal.ID, Action: "stop",
				Revision: goal.ControlRevision, Label: firstLine(goal.Spec.Template.Prompt)})
		}
	}
	for _, q := range e.queues {
		for _, item := range q.items {
			if item.RunID == run && (item.State == "admitted" || item.State == "running") {
				dependents = append(dependents, RecoveryDependent{Kind: "queue_item", ID: item.ID, Action: "abandon",
					Revision: uint64(len(q.events)), Workspace: q.key.Workspace, SessionID: q.key.SessionID,
					Label: firstLine(item.Request.Prompt)})
			}
		}
	}
	slices.SortFunc(dependents, func(a, b RecoveryDependent) int {
		return strings.Compare(a.Kind+a.ID, b.Kind+b.ID)
	})
	return dependents
}

func (e *Engine) ReleaseRecovery(request RecoveryReleaseRequest, owner string) (RecoveryReleaseResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return RecoveryReleaseResult{}, ErrClosed
	}
	if !safeID.MatchString(request.RequestID) || request.Kind != "run" && request.Kind != "process" || request.ID == "" ||
		request.OwnerInput == nil {
		return RecoveryReleaseResult{}, fmt.Errorf("%w: a recovery release needs a request ID, kind, ID and owner_input", ErrInvalid)
	}
	if err := request.OwnerInput.validate(""); err != nil {
		return RecoveryReleaseResult{}, err
	}
	registry := e.recovery.registry
	if prior := registry.requests[request.RequestID]; prior != nil {
		if prior.Kind != request.Kind || prior.ID != request.ID || prior.Workspace != filepath.Clean(request.Workspace) {
			return RecoveryReleaseResult{}, &RecoveryReleaseError{Code: "request_conflict", Message: "release request ID was used for another release"}
		}
		return RecoveryReleaseResult{Release: *prior, Held: e.checkWorkspaceAvailableLocked(prior.Workspace) != nil}, nil
	}
	if prior := registry.releases[releaseKey(request.Kind, request.ID)]; prior != nil {
		return RecoveryReleaseResult{}, &RecoveryReleaseError{Code: "already_released", Message: "the record was already released", Release: prior}
	}
	index := slices.IndexFunc(e.recovery.problems, func(p recordlog.Problem) bool { return p.Kind == request.Kind && p.ID == request.ID })
	if index < 0 {
		return RecoveryReleaseResult{}, &RecoveryReleaseError{Code: "not_found", Message: "no unreleased damaged record has that kind and ID"}
	}
	problem := e.recovery.problems[index]
	if !problem.Attributed {
		return RecoveryReleaseResult{}, &RecoveryReleaseError{Code: "recovery_operator_only",
			Message: "an unattributed record holds all execution; only the operator can recover it"}
	}
	if filepath.Clean(problem.Workspace) != filepath.Clean(request.Workspace) {
		return RecoveryReleaseResult{}, fmt.Errorf("%w: the release names another workspace than the record's", ErrInvalid)
	}
	if request.Kind == "run" {
		if dependents := e.recoveryDependentsLocked(RunID(problem.ID)); len(dependents) > 0 {
			return RecoveryReleaseResult{}, &RecoveryReleaseError{Code: "recovery_blocked",
				Message: "live work depends on the damaged run; end it first", BlockedBy: dependents}
		}
	}
	relative := problem.File
	if request.Kind == "process" {
		relative = filepath.Join("processes", filepath.Base(problem.File))
	}
	original := filepath.Join(registry.directory, relative)
	size, digest, err := fileDigest(original)
	if err != nil {
		return RecoveryReleaseResult{}, &RecoveryReleaseError{Code: "recovery_changed", Message: "the damaged record changed or vanished since startup"}
	}
	release := &RecoveryRelease{Version: 1, RequestID: request.RequestID, Kind: request.Kind, ID: request.ID, File: relative,
		Preserved: filepath.Join("recovery", "preserved", filepath.Dir(relative), request.ID+".jsonl"), SHA256: digest, Bytes: size,
		Workspace: filepath.Clean(problem.Workspace), RunRequestID: problem.RequestID, SessionID: problem.SessionID,
		OwnerRunID: problem.OwnerRunID, ReleasedAt: e.now(), Owner: owner}
	if err := registry.append(release); err != nil {
		return RecoveryReleaseResult{}, err
	}
	if err := movePreserved(original, filepath.Join(registry.directory, release.Preserved)); err != nil {
		return RecoveryReleaseResult{}, err
	}
	e.recovery.problems = slices.Delete(e.recovery.problems, index, index+1)
	e.recovery.workspaces, e.recovery.opaque = make(map[string]bool), false
	for _, remaining := range e.recovery.problems {
		if remaining.Attributed {
			e.recovery.workspaces[remaining.Workspace] = true
		} else {
			e.recovery.opaque = true
		}
	}
	if request.Kind == "process" {
		e.Processes.Release(request.ID)
	}
	return RecoveryReleaseResult{Release: *release, Held: e.checkWorkspaceAvailableLocked(release.Workspace) != nil}, nil
}

type RecoveryHold struct {
	Kind       string              `json:"kind"`
	ID         string              `json:"id"`
	Code       string              `json:"code"`
	Sequence   uint64              `json:"sequence"`
	Workspace  string              `json:"workspace"`
	RequestID  string              `json:"request_id,omitempty"`
	SessionID  string              `json:"session_id,omitempty"`
	OwnerRunID string              `json:"owner_run_id,omitempty"`
	Releasable bool                `json:"releasable"`
	BlockedBy  []RecoveryDependent `json:"blocked_by"`
}

type WorkspaceHolds struct {
	Held        bool           `json:"held"`
	ServiceWide bool           `json:"service_wide"`
	Holds       []RecoveryHold `json:"holds"`
	Released    int            `json:"released"`
}

func (e *Engine) WorkspaceHolds(workspace string) WorkspaceHolds {
	e.mu.Lock()
	defer e.mu.Unlock()
	holds := WorkspaceHolds{ServiceWide: e.recovery.opaque, Holds: []RecoveryHold{}}
	for _, problem := range e.recovery.problems {
		if !problem.Attributed || !overlapWorkspace(problem.Workspace, workspace) {
			continue
		}
		hold := RecoveryHold{Kind: problem.Kind, ID: problem.ID, Code: problem.Code, Sequence: problem.Sequence,
			Workspace: problem.Workspace, RequestID: problem.RequestID, SessionID: problem.SessionID,
			OwnerRunID: problem.OwnerRunID, BlockedBy: []RecoveryDependent{}}
		if problem.Kind == "run" {
			hold.BlockedBy = append(hold.BlockedBy, e.recoveryDependentsLocked(RunID(problem.ID))...)
		}
		holds.Holds = append(holds.Holds, hold)
	}
	for _, release := range e.recovery.registry.releases {
		if overlapWorkspace(release.Workspace, workspace) {
			holds.Released++
		}
	}
	holds.Held = holds.ServiceWide || len(holds.Holds) > 0
	return holds
}

type ReleasedRecord struct {
	RecoveryRelease
	ReleaseState
}

func (e *Engine) Releases() []ReleasedRecord {
	e.mu.Lock()
	defer e.mu.Unlock()
	records := []ReleasedRecord{}
	for key, release := range e.recovery.registry.releases {
		record := ReleasedRecord{RecoveryRelease: *release}
		if state := e.recovery.registry.states[key]; state != nil {
			record.ReleaseState = *state
		}
		records = append(records, record)
	}
	slices.SortFunc(records, func(a, b ReleasedRecord) int {
		if c := a.ReleasedAt.Compare(b.ReleasedAt); c != 0 {
			return c
		}
		return strings.Compare(a.Kind+a.ID, b.Kind+b.ID)
	})
	return records
}
