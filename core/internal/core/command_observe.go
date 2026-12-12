package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

const observationRejected = "command_observation_rejected"

type commandObservationError struct {
	Kind     string `json:"kind"`
	Sequence uint64 `json:"sequence,omitempty"`
	Reason   string `json:"reason"`
	cause    error
}

func (e *commandObservationError) Error() string { return e.Reason }
func (e *commandObservationError) Unwrap() error { return e.cause }

type commandDeclaration struct {
	Scope   evidence.Scope
	Basis   []uint64
	Revises uint64
}

func observationObject(raw json.RawMessage, keys ...string) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, fmt.Errorf("%w: expected an object", ErrInvalid)
	}
	fields := map[string]json.RawMessage{}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return nil, err
		}
		k := key.(string)
		if fields[k] != nil || len(keys) != 0 && !slices.Contains(keys, k) {
			return nil, fmt.Errorf("%w: duplicate or unknown field %q", ErrInvalid, k)
		}
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return nil, err
		}
		if len(keys) != 0 && string(v) == "null" {
			return nil, fmt.Errorf("%w: null %q", ErrInvalid, k)
		}
		fields[k] = v
	}
	return fields, nil
}

func parseCommandDeclaration(raw json.RawMessage) (d commandDeclaration, err error) {
	obj, err := observationObject(raw, "paths", "graph_plan", "basis_sequences", "revises_sequence")
	if err != nil {
		return d, err
	}
	plan, err := observationObject(obj["graph_plan"], "required_inputs", "artifact_paths")
	if err != nil {
		return d, err
	}
	d.Scope.GraphPlan = &evidence.GraphPlan{}
	if err = json.Unmarshal(obj["paths"], &d.Scope.Paths); err != nil {
		return d, err
	}
	if err = json.Unmarshal(plan["required_inputs"], &d.Scope.GraphPlan.RequiredInputs); err != nil {
		return d, err
	}
	if b := plan["artifact_paths"]; b != nil {
		if err = json.Unmarshal(b, &d.Scope.GraphPlan.ArtifactPaths); err != nil {
			return d, err
		}
	}
	if b := obj["basis_sequences"]; b != nil {
		if err = json.Unmarshal(b, &d.Basis); err != nil {
			return d, err
		}
	}
	if b := obj["revises_sequence"]; b != nil {
		if err = json.Unmarshal(b, &d.Revises); err != nil || d.Revises == 0 {
			return d, fmt.Errorf("%w: expected positive revises_sequence", ErrInvalid)
		}
	}
	d.Scope, err = evidence.Normalize(d.Scope)
	if err != nil {
		return d, err
	}
	if len(d.Basis) > evidence.MaxScopePaths || len(d.Scope.GraphPlan.ArtifactPaths) > 0 && len(d.Basis) == 0 {
		return d, fmt.Errorf("%w: cite bounded current-run read_file results for artifact classification", ErrInvalid)
	}
	slices.Sort(d.Basis)
	if slices.Contains(d.Basis, 0) || len(slices.Compact(slices.Clone(d.Basis))) != len(d.Basis) {
		return d, fmt.Errorf("%w: invalid or repeated basis sequence", ErrInvalid)
	}
	return d, nil
}

func observationWithin(p, root string) bool {
	return root == "." || p == root || strings.HasPrefix(p, root+"/")
}
func (d commandDeclaration) masks(p string) bool {
	p = strings.ToLower(p)
	return slices.ContainsFunc(d.Scope.GraphPlan.ArtifactPaths, func(a string) bool {
		a = strings.ToLower(a)
		return observationWithin(p, a) || observationWithin(a, p)
	})
}
func observationCovers(roots []string, p string) bool {
	return slices.ContainsFunc(roots, func(root string) bool { return observationWithin(p, root) })
}

func readBasis(call *provider.ToolCall, m *provider.Message) (string, string, error) {
	if call == nil || call.Hosted || call.Name != "read_file" || m == nil || m.Role != provider.ToolRole || m.IsError || call.ID == "" || call.ID != m.ToolCallID || len(m.ResultImages) != 0 {
		return "", "", fmt.Errorf("%w: basis is not a completed local read_file", ErrInvalid)
	}
	var a tools.ReadArguments
	if err := decodeRunTool(call.Arguments, &a); err != nil {
		return "", "", err
	}
	if a.Pages != nil || a.Images != nil && *a.Images {
		return "", "", fmt.Errorf("%w: paged or image read has no raw identity", ErrInvalid)
	}
	if !a.Ranged() {
		return a.Path, fmt.Sprintf("%x", sha256.Sum256([]byte(m.Content))), nil
	}
	var page struct {
		Path   string `json:"path"`
		Source string `json:"source_sha256"`
		Text   string `json:"text"`
	}
	if json.Unmarshal([]byte(m.Content), &page) != nil || page.Path != a.Path || len(page.Source) != 64 || page.Text == "" {
		return "", "", fmt.Errorf("%w: basis is not an observed text range", ErrInvalid)
	}
	return a.Path, page.Source, nil
}

func (d commandDeclaration) history(ctx context.Context, j *journal, run Run, argv []string, timeout int) (map[string]string, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.run.ID != run.ID || j.run.Request.Workspace != run.Request.Workspace || j.index.outputRedacted {
		return nil, fmt.Errorf("%w: observation history unavailable", ErrConflict)
	}
	proofs := map[string]string{}
	writes := map[string]bool{}
	var pending *provider.ToolCall
	var prior commandDeclaration
	var priorSeq uint64
	var priorTimeout int
	count := 0
	for _, arg := range argv {
		if filepath.IsAbs(arg) {
			rel, err := filepath.Rel(run.Request.Workspace, arg)
			if err != nil {
				continue
			}
			arg = rel
		}
		if arg != "" && filepath.IsLocal(arg) && slices.ContainsFunc(d.Scope.GraphPlan.ArtifactPaths, func(root string) bool {
			return observationWithin(strings.ToLower(filepath.Clean(arg)), strings.ToLower(root))
		}) {
			return nil, fmt.Errorf("%w: artifact masks command operand %q", ErrConflict, arg)
		}
	}
	err := j.scanLocked(0, j.run.Sequence, func(ev Event) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if ev.RunID != run.ID {
			return fmt.Errorf("%w: foreign observation history", ErrConflict)
		}
		if ev.Kind == "tool_started" {
			pending = ev.ToolCall
		}
		if slices.Contains(d.Basis, ev.Sequence) {
			if ev.Kind != "message" || ev.Redaction != nil {
				return fmt.Errorf("%w: expected read_file result at %d", ErrInvalid, ev.Sequence)
			}
			p, hash, err := readBasis(pending, ev.Message)
			if err != nil {
				return err
			}
			if !observationCovers(d.Scope.GraphPlan.RequiredInputs, p) || d.masks(p) {
				return fmt.Errorf("%w: basis %q must be observed as required source", ErrInvalid, p)
			}
			if old, ok := proofs[p]; ok && old != hash {
				return fmt.Errorf("%w: contradictory basis for %q", ErrConflict, p)
			}
			proofs[p] = hash
			count++
		}
		if ev.Message != nil {
			if pending != nil && !pending.Hosted && ev.Kind == "message" && ev.Message.Role == provider.ToolRole && pending.ID == ev.Message.ToolCallID {
				if pending.Name == "read_file" && !ev.Message.IsError {
					var a tools.ReadArguments
					if json.Unmarshal(pending.Arguments, &a) == nil && d.masks(filepath.Clean(a.Path)) {
						return fmt.Errorf("%w: artifact masks observed read %q", ErrConflict, a.Path)
					}
				}
				if priorSeq != 0 && pending.Name == "run_command" {
					var a struct {
						Argv    []string        `json:"argv"`
						Observe json.RawMessage `json:"observe"`
					}
					if json.Unmarshal(pending.Arguments, &a) == nil && a.Observe == nil && slices.Equal(a.Argv, argv) {
						priorSeq = 0
					}
				}
			}
			pending = nil
		}
		if ev.Kind == "file_write_started" && ev.File != nil {
			writes[ev.File.Path] = true
		}
		if ev.Kind == "lsp_edit_finished" && ev.LSPEditReceipt != nil {
			for _, f := range ev.LSPEditReceipt.Files {
				writes[f.Path] = true
			}
		}
		if ev.Kind == "command_started" && ev.Command != nil && slices.Equal(ev.Command.Receipt.Argv, argv) {
			priorSeq = 0
		}
		if ev.Kind == observationRejected && ev.ToolCall != nil {
			var a struct {
				Argv    []string        `json:"argv"`
				Timeout int             `json:"timeout_seconds"`
				Observe json.RawMessage `json:"observe"`
			}
			if err := json.Unmarshal(ev.ToolCall.Arguments, &a); err != nil {
				return err
			}
			if slices.Equal(a.Argv, argv) {
				var err error
				prior, err = parseCommandDeclaration(a.Observe)
				if err != nil {
					return err
				}
				priorSeq = ev.Sequence
				priorTimeout = a.Timeout
				if priorTimeout == 0 {
					priorTimeout = tools.DefaultCommandTimeout
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if count != len(d.Basis) {
		return nil, fmt.Errorf("%w: unobserved basis sequence", ErrInvalid)
	}
	if d.Revises != 0 && (d.Revises != priorSeq || timeout != priorTimeout) {
		return nil, fmt.Errorf("%w: revision must cite this check's outstanding pre-effect rejection", ErrConflict)
	}
	if priorSeq != 0 {
		for _, p := range prior.Scope.GraphPlan.RequiredInputs {
			if !slices.Contains(d.Scope.GraphPlan.RequiredInputs, p) {
				return nil, fmt.Errorf("%w: correction dropped required input %q", ErrConflict, p)
			}
			for _, a := range d.Scope.GraphPlan.ArtifactPaths {
				if observationWithin(strings.ToLower(a), strings.ToLower(p)) && !observationCovers(prior.Scope.GraphPlan.ArtifactPaths, a) {
					return nil, fmt.Errorf("%w: correction reclassified prior required source %q", ErrConflict, a)
				}
			}
		}
	}
	for p := range writes {
		if d.masks(p) || priorSeq != 0 && observationCovers(prior.Scope.Paths, p) && !observationCovers(d.Scope.Paths, p) {
			return nil, fmt.Errorf("%w: observation hides written target %q", ErrConflict, p)
		}
	}
	return proofs, nil
}

func verifyObservationBasis(ctx context.Context, store string, before evidence.Observation, basis map[string]string) error {
	for name, hash := range basis {
		matches := func(row evidence.Entry) bool { return row.Path == name && row.Kind == "file" && row.SHA256 == hash }
		if slices.ContainsFunc(before.Entries, matches) {
			continue
		}
		found := false
		for lo, hi := 0, before.Manifest.Count; lo < hi; {
			at := lo + (hi-lo)/2
			rows, err := evidence.ReadManifest(ctx, store, *before.Manifest, at, evidence.MaxEntries)
			if err != nil {
				return err
			}
			if name < rows[0].Path {
				hi = at
				continue
			}
			if name > rows[len(rows)-1].Path {
				lo = at + len(rows)
				continue
			}
			found = slices.ContainsFunc(rows, matches)
			break
		}
		if !found {
			return fmt.Errorf("%w: stale or unverifiable basis for %q; read it again", ErrConflict, name)
		}
	}
	return nil
}

func (r runTools) splitCommandObservation(executor *tools.Executor, call provider.ToolCall) (provider.ToolCall, *commandDeclaration, error) {
	var args map[string]json.RawMessage
	if json.Unmarshal(call.Arguments, &args) != nil || args["observe"] == nil {
		return call, nil, nil
	}
	if !r.run.Request.AllowExec || !executor.Policy.Exec {
		return call, nil, tools.ErrPermission
	}
	if call.Name != "run_command" || r.run.Request.Evidence != nil {
		return call, nil, fmt.Errorf("%w: command observation cannot replace request evidence", ErrInvalid)
	}
	args, err := observationObject(call.Arguments)
	if err != nil {
		return call, nil, err
	}
	seen := map[string]bool{}
	for k := range args {
		folded := strings.ToLower(k)
		if seen[folded] {
			return call, nil, fmt.Errorf("%w: ambiguous command field %q", ErrInvalid, k)
		}
		seen[folded] = true
	}
	d, err := parseCommandDeclaration(args["observe"])
	if err != nil {
		return call, nil, err
	}
	delete(args, "observe")
	stripped := call
	stripped.Arguments, err = json.Marshal(args)
	return stripped, &d, err
}

func (r runTools) prepareCommandObservation(ctx context.Context, executor *tools.Executor, call provider.ToolCall) (provider.ToolCall, error) {
	stripped, d, err := r.splitCommandObservation(executor, call)
	if err != nil || d == nil {
		return call, err
	}
	var cmd struct {
		Argv    []string `json:"argv"`
		Timeout int      `json:"timeout_seconds"`
	}
	if err := tools.CheckArgumentNames(call.Arguments, &cmd); err != nil {
		return call, fmt.Errorf("%w: %v", tools.ErrArguments, err)
	}
	if err := json.Unmarshal(call.Arguments, &cmd); err != nil {
		return call, err
	}
	if cmd.Timeout == 0 {
		cmd.Timeout = tools.DefaultCommandTimeout
	}
	r.engine.mu.Lock()
	active := r.engine.runs[r.run.ID]
	r.engine.mu.Unlock()
	if active == nil {
		return call, ErrNotFound
	}
	j := active.journal
	proofs, err := d.history(ctx, j, r.run, cmd.Argv, cmd.Timeout)
	if err != nil {
		return call, err
	}
	run := r.run
	run.Request.Evidence = &d.Scope
	store := filepath.Join(journalDirectory(j), "evidence-manifests")
	installObservationCallbacks(ctx, j, run, executor, func(o evidence.Observation) error { return verifyObservationBasis(ctx, store, o, proofs) })
	start := executor.CommandStarted
	executor.CommandStarted = func(receipt tools.CommandReceipt) error {
		if err := start(receipt); err != nil {
			j.mu.Lock()
			ev, writeErr := j.appendLocked(Event{Kind: observationRejected, ToolCall: &call, Text: err.Error()})
			j.mu.Unlock()
			if writeErr == nil {
				err = r.recordCommandAdmission(j, call, d.Scope, receipt.Argv, err)
			}
			return errors.Join(&commandObservationError{Kind: observationRejected, Sequence: ev.Sequence, Reason: err.Error(), cause: err}, writeErr)
		}
		return nil
	}
	return stripped, nil
}

func (r runTools) recordCommandAdmission(j *journal, call provider.ToolCall, scope evidence.Scope, argv []string, cause error) error {
	r.engine.mu.Lock()
	defer r.engine.mu.Unlock()
	run, _ := j.state()
	if err := goalEffectLocked(r.engine.goals, r.engine.closed, r.engine.checkWorkspaceAvailableLocked, run); err != nil {
		return err
	}
	active := r.engine.runs[run.ID]
	if run.State != Running || active == nil || active.ctx == nil || active.ctx.Err() != nil ||
		!errors.Is(cause, ErrInvalid) && !errors.Is(cause, ErrConflict) && !errors.Is(cause, ErrNotFound) {
		return cause
	}
	var partial incompleteAdmission
	fingerprint := func(condition, observed string) (string, error) {
		key, err := json.Marshal(struct {
			Argv                []string
			Scope               evidence.Scope
			Condition, Observed string
		}{argv, scope, condition, observed})
		return fmt.Sprintf("%x", sha256.Sum256(key)), err
	}
	condition, observed := cause.Error(), ""
	if errors.As(cause, &partial) {
		condition, observed = "incomplete:"+partial.structural, partial.observation
	}
	current, err := fingerprint(condition, observed)
	if err != nil {
		return err
	}
	original, err := json.Marshal(call)
	if err != nil {
		return err
	}
	diagnosis := GraphAdmissionFailure{
		RequestID: call.ID, RequestSHA256: fmt.Sprintf("%x", sha256.Sum256(original)),
		Stage: "evidence", Cause: boundedAdmissionText(cause.Error()),
		Fingerprint:    current,
		RetryCondition: "No process started. Change the observed condition or use a different evidenced approach; keep required inputs and report what remains unverified.",
	}
	return r.engine.recordAdmissionCondition(j, "command", diagnosis, cause)
}

func installObservationCallbacks(ctx context.Context, j *journal, run Run, executor *tools.Executor, check func(evidence.Observation) error) {
	var before evidence.Observation
	var seq uint64
	executor.CommandStarted = func(receipt tools.CommandReceipt) error {
		var err error
		before, err = captureWorkspace(ctx, journalDirectory(j), run.Request, false)
		if err != nil {
			return err
		}
		if run.Request.Evidence.GraphPlan != nil && !before.Complete {
			return incompleteObservation("", before)
		}
		if check != nil {
			if err := check(before); err != nil {
				return err
			}
		}
		b, err := json.Marshal(receipt)
		if err != nil {
			return err
		}
		j.mu.Lock()
		defer j.mu.Unlock()
		event := Event{Kind: "command_started", Command: &CommandEvidence{Receipt: receipt, Before: before}}
		if check != nil {
			event.Text = "Declared observation only. Read evidence verifies source identities, not all command dependencies or the semantics of artifact generation."
		}
		ev, err := j.appendReservedLocked(event, (8<<20)+len(b))
		seq = ev.Sequence
		return err
	}
	executor.CommandFinished = func(receipt tools.CommandReceipt) error {
		after, err := captureWorkspace(context.WithoutCancel(ctx), journalDirectory(j), run.Request, false)
		if err != nil {
			after.Complete, after.SHA256 = false, ""
			after.Problems = append(after.Problems, err.Error())
		}
		return errors.Join(err, j.append(Event{Kind: "command_finished", Command: &CommandEvidence{Receipt: receipt, StartedSequence: seq, Before: before, After: &after}}))
	}
}

func installRunCommandReceipts(ctx context.Context, j *journal, run Run, ex *tools.Executor) {
	if run.Request.Evidence != nil {
		installObservationCallbacks(ctx, j, run, ex, nil)
	} else if run.Request.Loop.Version == 1 {
		ex.CommandFinished = func(receipt tools.CommandReceipt) error {
			if receipt.Outside == nil {
				return nil
			}
			record := tools.CommandReceipt{ToolCallID: receipt.ToolCallID, Outcome: receipt.Outcome, Outside: receipt.Outside}
			return j.append(Event{Kind: "command_targets_observed", Command: &CommandEvidence{Receipt: record}})
		}
	}
}
