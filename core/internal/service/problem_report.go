package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/diagnostics"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/vcs"
	p "github.com/bivlabs/biv/core/protocol"
)

type ProblemReports struct {
	Runs   problemReportRuns
	Bodies *diagnostics.Store
}

type problemReportRuns interface {
	diagnosticsRuns
	List() []core.Run
}

var errProblemReportNotReady = errors.New("problem reports are not ready yet")

func (s *ProblemReports) WriteProblemReport(ctx context.Context, run core.Run, args runtools.ProblemReportArgs) (runtools.ProblemReportResult, error) {
	if s.Runs == nil {
		return runtools.ProblemReportResult{}, errProblemReportNotReady
	}
	target, ok := problemReportTarget(s.Runs.List(), run)
	if !ok {
		return runtools.ProblemReportResult{Refused: runtools.ProblemReportNothing}, nil
	}
	target, _, err := s.Runs.Status(target.ID)
	if err != nil {
		return runtools.ProblemReportResult{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return runtools.ProblemReportResult{}, fmt.Errorf("find the home folder to shorten: %w", err)
	}
	bundle, err := diagnosticsBundle(ctx, s.Runs, s.Bodies, target, home)
	if err != nil {
		return runtools.ProblemReportResult{}, err
	}
	asked, words := problemReportUnwrap(target.Request.Prompt), problemReportUnwrap(args.Words)
	final := &diagnosticsMasker{home: home}
	lang := present.LiveLanguage(run, present.LiveLanguage(target, present.English))
	text := final.text(problemReportText(present.ProblemReportWords(lang), bundle, asked, words))
	masked := p.ExportMasked{Secrets: bundle.Masked.Secrets + final.counts.Secrets, HomePaths: bundle.Masked.HomePaths + final.counts.HomePaths}
	text = strings.Replace(text, problemReportCounts, fmt.Sprintf("masked_secrets: %d\nmasked_home_paths: %d\n", masked.Secrets, masked.HomePaths), 1)
	out := runtools.ProblemReportResult{Turn: string(bundle.Turn), State: bundle.State, FailureSeen: bundle.Failure != nil, Masked: masked}
	if f := bundle.Failure; f != nil {
		out.FailureCategory, out.FailureReason = f.Category, f.FailureReason
	}
	if err := vcs.ExcludeLocally(run.Request.Workspace, vcs.ProblemReportPattern); err != nil {
		return runtools.ProblemReportResult{}, fmt.Errorf("keep the problem report out of git: %w", err)
	}
	f, err := os.CreateTemp(run.Request.Workspace, vcs.ProblemReportPattern)
	if err != nil {
		return runtools.ProblemReportResult{}, err
	}
	if _, err := f.WriteString(text); err != nil {
		return runtools.ProblemReportResult{}, errors.Join(err, f.Close(), os.Remove(f.Name()))
	}
	if err := f.Close(); err != nil {
		return runtools.ProblemReportResult{}, errors.Join(err, os.Remove(f.Name()))
	}
	out.File, _ = exportShortenHome(f.Name(), home)
	return out, nil
}

func problemReportTarget(runs []core.Run, run core.Run) (core.Run, bool) {
	var best core.Run
	found := false
	for _, r := range runs {
		if r.ID == run.ID || r.SessionID != run.SessionID || r.ParentRunID != "" || r.SessionIndex >= run.SessionIndex ||
			r.Request.Workspace != run.Request.Workspace || !diagnosticsSettled(r.State) {
			continue
		}
		if !found || r.SessionIndex > best.SessionIndex {
			best, found = r, true
		}
	}
	return best, found
}

func problemReportUnwrap(text string) string {
	var joined strings.Builder
	var at []int
	for i := range len(text) {
		if text[i] != '\n' && text[i] != '\r' {
			joined.WriteByte(text[i])
			at = append(at, i)
		}
	}
	flat := joined.String()
	drop := make([]bool, len(text))
	for _, value := range memory.SecretValues(flat) {
		for from := 0; value != ""; {
			i := strings.Index(flat[from:], value)
			if i < 0 {
				break
			}
			for k := at[from+i]; k < at[from+i+len(value)-1]; k++ {
				drop[k] = text[k] == '\n' || text[k] == '\r'
			}
			from += i + len(value)
		}
	}
	var b strings.Builder
	for i := range len(text) {
		if !drop[i] {
			b.WriteByte(text[i])
		}
	}
	return b.String()
}

const problemReportCounts = "masked_counts\n"

const problemReportTime = "2006-01-02 15:04:05"

func problemReportText(say present.ProblemReportText, d p.TurnDiagnostics, asked, words string) string {
	var b strings.Builder
	field := func(key, value string) {
		if value != "" && value != "0" {
			b.WriteString(key + ": " + value + "\n")
		}
	}
	b.WriteString("# " + say.Title + "\n\n")
	field("turn", string(d.Turn))
	field("conversation", string(d.Thread))
	field("state", d.State)
	b.WriteString("failure_seen: " + strconv.FormatBool(d.Failure != nil) + "\n")
	if f := d.Failure; f != nil {
		field("failure_category", f.Category)
		field("failure_reason", f.FailureReason)
		field("failure_action", f.FailureAction)
		field("outcome", f.Outcome)
		field("http_status", strconv.Itoa(f.HTTPStatus))
	}
	b.WriteString("sent: false\n" + problemReportCounts)
	b.WriteString("\n## " + say.Asked + "\n\n" + problemReportIndent(say, asked))
	b.WriteString("\n## " + say.Said + "\n\n" + problemReportIndent(say, words))
	b.WriteString("\n## " + say.Did + "\n\n")
	if d.LogDropped > 0 {
		b.WriteString(say.Dropped(d.LogDropped) + "\n")
	}
	for _, line := range d.Log {
		b.WriteString("- " + line.Time.UTC().Format(problemReportTime) + " " + line.Kind)
		if line.Detail != "" {
			b.WriteString(" " + line.Detail)
		}
		b.WriteString("\n")
	}
	b.WriteString("\n## " + say.Wrong + "\n\n")
	if d.Failure == nil && d.Error == "" {
		b.WriteString(say.NoFailure + "\n")
	}
	field("error", d.Error)
	b.WriteString("\n## " + say.Saw + "\n\n")
	for _, body := range d.Bodies {
		b.WriteString("- " + body.Time.UTC().Format(problemReportTime) + " " + body.ID)
		for _, kv := range [][2]string{{"failure_reason", body.FailureReason}, {"http_status", strconv.Itoa(body.HTTPStatus)},
			{"provider_code", body.ProviderCode}, {"body_bytes", strconv.Itoa(body.BodyBytes)}} {
			if kv[1] != "" && kv[1] != "0" {
				b.WriteString(" " + kv[0] + "=" + kv[1])
			}
		}
		b.WriteString("\n")
	}
	if len(d.Bodies) > 0 {
		b.WriteString(say.Bodies + "\n\n    biv diagnostics " + string(d.Turn) + "\n")
	}
	in := d.Input
	b.WriteString("\n## " + say.Input + "\n\n")
	for _, kv := range [][2]string{{"prompt_bytes", strconv.Itoa(in.PromptBytes)}, {"context_bytes", strconv.Itoa(in.ContextBytes)},
		{"limit_bytes", strconv.Itoa(in.LimitBytes)}, {"estimated_tokens", strconv.FormatInt(in.EstimatedTokens, 10)},
		{"input_budget_tokens", strconv.FormatInt(in.InputBudgetTokens, 10)}, {"window_tokens", strconv.FormatInt(in.WindowTokens, 10)},
		{"last_input_tokens", strconv.FormatInt(in.LastInputTokens, 10)}} {
		field(kv[0], kv[1])
	}
	return b.String()
}

func problemReportIndent(say present.ProblemReportText, text string) string {
	if strings.TrimSpace(text) == "" {
		return "    " + say.Nothing + "\n"
	}
	lines := strings.Split(strings.TrimRight(text, "\r\n"), "\n")
	for i, line := range lines {
		lines[i] = "    " + strings.TrimRight(line, "\r")
	}
	return strings.Join(lines, "\n") + "\n"
}
