package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/diagnostics"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

const (
	diagnosticsMaxBytes  = 768 << 10
	diagnosticsMaxDetail = 512
	diagnosticsMaxBodies = 8
)

type TurnDiagnostics struct{ *Threads }

func (s TurnDiagnostics) Read(ctx context.Context, who control.Principal, q p.TurnDiagnosticsParams) (p.TurnDiagnostics, error) {
	if err := require(who, control.ManageGrant); err != nil {
		return p.TurnDiagnostics{}, err
	}
	if err := require(who, "read"); err != nil {
		return p.TurnDiagnostics{}, err
	}
	id := core.RunID(q.Turn)
	run, _, err := s.Engine.Status(id)
	if err != nil {
		return p.TurnDiagnostics{}, err
	}
	if !access.Workspace(who, run.Request.Workspace) {
		return p.TurnDiagnostics{}, control.ErrForbidden
	}
	if !diagnosticsSettled(run.State) {
		return p.TurnDiagnostics{}, core.ErrConflict
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p.TurnDiagnostics{}, fmt.Errorf("find the home folder to shorten: %w", err)
	}
	return diagnosticsBundle(ctx, s.Engine, s.Engine.Diagnostics, run, home)
}

func diagnosticsSettled(state core.State) bool {
	switch state {
	case core.Completed, core.Failed, core.Cancelled, core.Interrupted:
		return true
	}
	return false
}

type diagnosticsRuns interface {
	Status(core.RunID) (core.Run, <-chan struct{}, error)
	EventBatch(core.RunID, uint64) (core.Run, []core.Event, <-chan struct{}, error)
}

func diagnosticsBundle(ctx context.Context, runs diagnosticsRuns, bodies *diagnostics.Store, run core.Run, home string) (p.TurnDiagnostics, error) {
	id := run.ID
	m := &diagnosticsMasker{home: home}
	out := p.TurnDiagnostics{Turn: p.TurnID(id), Thread: p.ThreadID(run.SessionID), State: string(run.State), Error: m.text(run.Error),
		Log: []p.DiagnosticsLine{}, Bodies: []p.DiagnosticsBody{}, Input: p.DiagnosticsInput{PromptBytes: len(run.Request.Prompt)}}
	if f := run.Failure; f != nil {
		out.Failure = &p.DiagnosticsFailure{Category: f.Category, Reason: f.Reason, FailureReason: f.FailureReason,
			FailureAction: f.FailureAction, Outcome: f.Outcome, HTTPStatus: f.Status}
	}
	var lines []p.DiagnosticsLine
	var lineMasks []p.ExportMasked
	var refs []string
	for pos := uint64(0); pos < run.Sequence; {
		if err := ctx.Err(); err != nil {
			return p.TurnDiagnostics{}, err
		}
		_, batch, _, err := runs.EventBatch(id, pos)
		if err != nil {
			return p.TurnDiagnostics{}, err
		}
		if len(batch) == 0 {
			return p.TurnDiagnostics{}, io.ErrUnexpectedEOF
		}
		for _, ev := range batch {
			pos = ev.Sequence
			if ev.Sequence > run.Sequence {
				break
			}
			if ev.RunID != id {
				continue
			}
			if d := ev.Recovery; d != nil && d.DiagnosticRef != "" {
				refs = append(refs, d.DiagnosticRef)
			}
			diagnosticsInput(&out.Input, ev)
			line := &diagnosticsMasker{home: home}
			lines = append(lines, p.DiagnosticsLine{Sequence: ev.Sequence, Time: ev.Time, Kind: ev.Kind,
				Detail: diagnosticsCut(line.text(diagnosticsDetail(ev)), diagnosticsMaxDetail)})
			lineMasks = append(lineMasks, line.counts)
		}
	}
	if err := diagnosticsBodies(bodies, &out, m, id, refs); err != nil {
		return p.TurnDiagnostics{}, err
	}
	return diagnosticsFit(out, m.counts, lines, lineMasks)
}

func diagnosticsBodies(bodies *diagnostics.Store, out *p.TurnDiagnostics, m *diagnosticsMasker, id core.RunID, refs []string) error {
	if bodies == nil {
		return nil
	}
	seen := map[string]bool{}
	var unique []string
	for _, ref := range refs {
		if !seen[ref] {
			seen[ref] = true
			unique = append(unique, ref)
		}
	}
	if len(unique) > diagnosticsMaxBodies {
		unique = unique[len(unique)-diagnosticsMaxBodies:]
	}
	for _, ref := range unique {
		record, err := bodies.Get(ref)
		if errors.Is(err, diagnostics.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if record.RunID != string(id) {
			continue
		}
		out.Bodies = append(out.Bodies, p.DiagnosticsBody{ID: record.ID, Time: record.CreatedAt, FailureReason: record.Reason,
			HTTPStatus: record.HTTPStatus, ProviderCode: record.ProviderCode, Body: m.text(record.Body),
			BodyBytes: record.BodyBytes, Truncated: record.Truncated})
	}
	return nil
}

func diagnosticsFit(out p.TurnDiagnostics, masked p.ExportMasked, lines []p.DiagnosticsLine, lineMasks []p.ExportMasked) (p.TurnDiagnostics, error) {
	all := masked
	for _, n := range lineMasks {
		all.Secrets, all.HomePaths = all.Secrets+n.Secrets, all.HomePaths+n.HomePaths
	}
	out.Masked, out.LogDropped = all, len(lines)
	base, err := json.Marshal(out)
	if err != nil {
		return p.TurnDiagnostics{}, err
	}
	size := len(base)
	sizes := make([]int, len(lines))
	for i, line := range lines {
		data, err := json.Marshal(line)
		if err != nil {
			return p.TurnDiagnostics{}, err
		}
		sizes[i] = len(data) + 1
		size += sizes[i]
	}
	drop := 0
	for ; size > diagnosticsMaxBytes && drop < len(lines); drop++ {
		size -= sizes[drop]
	}
	for _, n := range lineMasks[drop:] {
		masked.Secrets, masked.HomePaths = masked.Secrets+n.Secrets, masked.HomePaths+n.HomePaths
	}
	out.Masked, out.LogDropped = masked, drop
	out.Log = append(out.Log, lines[drop:]...)
	return out, nil
}

func diagnosticsDetail(ev core.Event) string {
	var b strings.Builder
	add := func(key, value string) {
		if value == "" || value == "0" {
			return
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(key + "=" + value)
	}
	if r := ev.Run; r != nil {
		add("state", string(r.State))
		add("error", r.Error)
	}
	if d := ev.Recovery; d != nil {
		add("failure_reason", d.FailureReason)
		add("failure_action", d.FailureAction)
		add("outcome", d.Outcome)
		add("phase", d.Phase)
		add("provider_code", d.ProviderCode)
		add("http_status", strconv.Itoa(d.Status))
	}
	if c := ev.ToolCall; c != nil {
		add("tool", c.Name)
	}
	if m := ev.ModelMetrics; m != nil {
		add("duration_ms", strconv.FormatInt(m.DurationMS, 10))
		add("succeeded", strconv.FormatBool(m.Succeeded))
	}
	if c := ev.Context; c != nil {
		add("context_bytes", strconv.Itoa(c.Bytes))
		add("limit_bytes", strconv.Itoa(c.LimitBytes))
		add("decision", c.Decision)
	}
	if u := ev.Usage; u != nil && u.Known {
		add("input_tokens", strconv.FormatInt(u.InputTokens, 10))
	}
	return b.String()
}

func diagnosticsInput(in *p.DiagnosticsInput, ev core.Event) {
	if c := ev.Context; c != nil {
		in.ContextBytes, in.LimitBytes = c.Bytes, c.LimitBytes
		in.InputBudgetTokens, in.WindowTokens = c.InputBudgetTokens, c.WindowTokens
		if c.EstimatedTokens != nil {
			in.EstimatedTokens = *c.EstimatedTokens
		}
	}
	if u := ev.Usage; u != nil && u.Known {
		in.LastInputTokens = u.InputTokens
	}
}

type diagnosticsMasker struct {
	home   string
	counts p.ExportMasked
}

func (m *diagnosticsMasker) text(s string) string {
	if s == "" {
		return s
	}
	s, n := exportShortenHome(s, m.home)
	m.counts.HomePaths += n
	s, n = memory.MaskSecrets(s)
	m.counts.Secrets += n
	return s
}

func diagnosticsCut(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}
