package core

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/provider"
)

type workFinal struct {
	event     Event
	candidate *provider.WorkDisposition
}

func workEventReference(event Event) (WorkEventRef, error) {
	raw, err := json.Marshal(event)
	if err != nil {
		return WorkEventRef{}, err
	}
	return WorkEventRef{event.RunID, event.Sequence, fmt.Sprintf("%x", sha256.Sum256(raw))}, nil
}

func workSpan(text, quote string, maximum int) (WorkSpan, bool) {
	if len(quote) == 0 || len(quote) > maximum || !utf8.ValidString(quote) || strings.TrimSpace(quote) == "" {
		return WorkSpan{}, false
	}
	at := strings.Index(text, quote)
	if at < 0 || strings.Contains(text[at+1:], quote) {
		return WorkSpan{}, false
	}
	start := utf8.RuneCountInString(text[:at])
	return WorkSpan{quote, start, start + utf8.RuneCountInString(quote)}, true
}

func (e *Engine) workDispositionLocked(j *journal, run Run, final workFinal, audit *CompletionAudit) *WorkDisposition {
	candidate := final.candidate
	if run.Request.WorkDisposition.Version != 1 || validateWorkDisposition(run.Request) != nil ||
		run.ParentRunID != "" || candidate == nil || final.event.Message == nil ||
		final.event.Kind != "message" || final.event.Message.Role != provider.Assistant ||
		len(final.event.Message.ToolCalls) != 0 || final.event.RunID != run.ID ||
		final.event.Redaction != nil || candidate.Remaining == nil || candidate.Decisions == nil ||
		candidate.Evidence == nil || len(candidate.Remaining) > 16 || len(candidate.Decisions) > 16 ||
		len(candidate.Evidence) > 32 {
		return nil
	}
	j.mu.Lock()
	current := j.index.assistant == final.event.Sequence && !j.index.outputRedacted && len(j.index.pending) == 0
	j.mu.Unlock()
	if !current || !slices.Contains([]string{"completed", "answered", "partial", "deferred", "blocked"}, candidate.Kind) {
		return nil
	}
	closed := candidate.Kind == "completed" || candidate.Kind == "answered"
	if closed != (len(candidate.Remaining) == 0) ||
		(candidate.Kind == "blocked" || candidate.Kind == "deferred") && candidate.ReasonQuote == "" {
		return nil
	}
	text := final.event.Message.Content
	summary, ok := workSpan(text, candidate.SummaryQuote, 512)
	if !ok {
		return nil
	}
	ref, err := workEventReference(final.event)
	if err != nil {
		return nil
	}
	result := &WorkDisposition{Version: 1, Origin: "model", Final: ref, Kind: candidate.Kind, Summary: summary,
		Remaining: []WorkRemainingItem{}, Decisions: []WorkDecisionRef{}, Evidence: []WorkEvidenceRef{}}
	if candidate.ReasonQuote != "" {
		reason, ok := workSpan(text, candidate.ReasonQuote, 1024)
		if !ok {
			return nil
		}
		result.Reason = &reason
	}
	for _, item := range candidate.Remaining {
		quote, ok := workSpan(text, item.Quote, 4096)
		reason, reasonOK := workSpan(text, item.ReasonQuote, 1024)
		if !ok || !reasonOK {
			return nil
		}
		result.Remaining = append(result.Remaining, WorkRemainingItem{quote, reason})
	}
	if !e.workResultSourcesLocked(run, candidate, result) {
		return nil
	}
	if candidate.ResolvesQuote != "" {
		statement, ok := workSpan(text, candidate.ResolvesQuote, 4096)
		if !ok || run.Request.WorkDisposition.Resume == nil {
			return nil
		}
		result.Resolves = &WorkResolutionClaim{*run.Request.WorkDisposition.Resume, statement}
	}
	if run.Request.WorkDisposition.Resume != nil {
		result.Resolution = e.workResolutionLocked(run, final.event, result, audit)
	}
	return result
}

func (e *Engine) workReceiptLocked(id RunID, sequence uint64) (Run, Event, *WorkDisposition, error) {
	active := e.runs[id]
	if active == nil || e.quarantinedRunLocked(id) {
		return Run{}, Event{}, nil, workError("work_pending_not_found", "The original pending record is unavailable.")
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	run := snapshotRun(j.run)
	if sequence == 0 || sequence > run.Sequence {
		return run, Event{}, nil, workError("work_pending_not_found", "The original pending receipt does not exist.")
	}
	event, err := j.eventLocked(sequence)
	if err != nil {
		return run, Event{}, nil, workError("work_pending_unavailable", "The pending receipt could not be read.")
	}
	if event.Kind != "completion_audit" || event.Audit == nil || event.Audit.WorkDisposition == nil {
		return run, event, nil, workError("work_pending_not_found", "This record has no pending work result.")
	}
	result := event.Audit.WorkDisposition
	if sequence == run.Sequence {
		return run, event, nil, workError("work_pending_not_final", "The original result has no durable completion.")
	}
	terminal, err := j.eventLocked(sequence + 1)
	if err != nil || terminal.Kind != "state" || terminal.Run == nil || terminal.Run.State != Completed ||
		run.State != Completed || event.Redaction != nil || j.index.outputRedacted ||
		result.Version != 1 || result.Origin != "model" || result.Final.RunID != id ||
		result.Final.Sequence == 0 || result.Final.Sequence >= sequence || run.Request.Import != nil ||
		run.Request.WorkDisposition.Version != 1 || run.ParentRunID != "" {
		return run, event, nil, workError("work_pending_not_final", "The original result is not a final work receipt.")
	}
	answer, err := j.eventLocked(result.Final.Sequence)
	if err != nil || answer.Kind != "message" || answer.Message == nil ||
		answer.Message.Role != provider.Assistant || len(answer.Message.ToolCalls) != 0 ||
		answer.Redaction != nil || j.index.assistant != result.Final.Sequence {
		return run, event, nil, workError("work_pending_changed", "The original answer is no longer available unchanged.")
	}
	ref, err := workEventReference(answer)
	if err != nil || ref != result.Final {
		return run, event, nil, workError("work_pending_changed", "The original answer reference no longer matches.")
	}
	if !storedWorkShape(run, event, answer, result) {
		return run, event, nil, workError("work_pending_changed", "The work result does not match its original answer and request.")
	}
	return run, event, result, nil
}

func storedWorkShape(run Run, receipt, answer Event, result *WorkDisposition) bool {
	if result.Remaining == nil || result.Decisions == nil || result.Evidence == nil ||
		len(result.Remaining) > 16 || len(result.Decisions) > 16 || len(result.Evidence) > 32 {
		return false
	}
	if !slices.Contains([]string{"completed", "answered", "partial", "deferred", "blocked"}, result.Kind) {
		return false
	}
	closed := result.Kind == "completed" || result.Kind == "answered"
	if closed != (len(result.Remaining) == 0) ||
		(result.Kind == "deferred" || result.Kind == "blocked") && result.Reason == nil {
		return false
	}
	matches := func(span WorkSpan, maximum int) bool {
		actual, ok := workSpan(answer.Message.Content, span.Text, maximum)
		return ok && actual == span
	}
	if !matches(result.Summary, 512) || result.Reason != nil && !matches(*result.Reason, 1024) {
		return false
	}
	for _, item := range result.Remaining {
		if !matches(item.Text, 4096) || !matches(item.Reason, 1024) {
			return false
		}
	}
	if result.Resolves != nil && (run.Request.WorkDisposition.Resume == nil ||
		result.Resolves.Item != *run.Request.WorkDisposition.Resume || !matches(result.Resolves.Statement, 4096)) {
		return false
	}
	check := result.Resolution
	if (check != nil) != (run.Request.WorkDisposition.Resume != nil) {
		return false
	}
	if check != nil {
		if check.Blockers == nil || check.Repairs == nil || check.Through == nil ||
			len(check.Blockers) > 64 || len(check.Repairs) > 64 || len(check.Through) > maxRecoveryRuns ||
			check.State != "pending" && check.State != "reported_resolved" {
			return false
		}
		if check.State == "reported_resolved" && (result.Resolves == nil || !closed ||
			len(check.Blockers) != 0 || len(receipt.Audit.Findings) != 0 || len(receipt.Audit.Problems) != 0) {
			return false
		}
	}
	return true
}
