package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/agent"
	"github.com/bivlabs/biv/core/internal/agent/artifactcheck"
	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
)

type CompletionAudit struct {
	Findings        []AuditFinding   `json:"findings"`
	Problems        []string         `json:"problems,omitempty"`
	WorkDisposition *WorkDisposition `json:"work_disposition,omitempty"`
}

type AuditFinding = agent.AuditFinding

const maxAuditFindings = 64

func markerLines(text string) map[string]int { return agent.MarkerLines(text) }

func (e *Engine) completionAudit(j *journal, run Run, lastTurn bool) (*CompletionAudit, *Event, error) {
	j.mu.Lock()
	final, baselineSequence := j.index.activityFinal, j.index.baseline
	replaced := maps.Clone(j.replaced)
	j.mu.Unlock()
	if final == 0 {
		return nil, nil, nil
	}
	_, events, _, err := j.snapshot(0)
	if err != nil {
		if run.Request.Loop.Version == 1 {
			return nil, nil, fmt.Errorf("read completion evidence: %w", err)
		}
		return &CompletionAudit{Findings: []AuditFinding{}, Problems: []string{"read run journal: " + err.Error()}}, nil, nil
	}
	var loop *completionEvidence
	if run.Request.Loop.Version == 1 {
		loop = &completionEvidence{read: e.workspaceTools(run.Request.Workspace).PreviewFile}
		if active := e.runs[run.ID]; active != nil {
			loop.ctx = active.ctx
		}
	}
	audit := e.auditEvents(run, events, final, baselineSequence, replaced, loop)
	if loop == nil {
		return &audit, nil, nil
	}
	verdict := loop.verdict(audit, lastTurn)
	verdict.CompletionVerdict.Sources = researchClaims(events, final)
	return &audit, verdict, nil
}

func (e *Engine) auditEvents(run Run, events []Event, final, baselineSequence uint64, replaced map[string]map[string]int, loop *completionEvidence) CompletionAudit {
	audit := CompletionAudit{Findings: []AuditFinding{}}
	evidence := agent.NewCompletionEvidence()
	for _, event := range events {
		passed := evidence.Observe(event.Kind, event.Sequence == final, event.Message, event.ToolCall)
		if loop != nil {
			loop.observe(run.Request, event, passed)
		}
	}
	if e.Processes != nil {
		for _, record := range e.Processes.List() {
			if record.Owner.RunID == string(run.ID) && record.State == processes.Completed &&
				record.ExitCode != nil && *record.ExitCode == 0 {
				for kind := range agent.CommandKinds(record.Request.Argv) {
					evidence.Passed[kind] = true
				}
			}
		}
	}
	audit.Findings = append(audit.Findings, agent.AuditClaims(evidence.Answer, evidence.Passed)...)
	markers, problems := e.auditWrites(run, events, evidence.FileChanges(replaced), baselineSequence)
	audit.Findings = append(audit.Findings, markers...)
	audit.Problems = append(audit.Problems, problems...)
	if len(audit.Findings) > maxAuditFindings {
		audit.Findings = audit.Findings[:maxAuditFindings]
		audit.Problems = append(audit.Problems, fmt.Sprintf("findings past the first %d were dropped", maxAuditFindings))
	}
	audit.Findings = append(audit.Findings, evidence.RenameBreaks()...)
	return audit
}

type completionEvidence struct {
	looprules.CompletionFacts
	page      RenderedPage
	ctx       context.Context
	read      func(string, int) ([]byte, error)
	criteria  []artifactcheck.Criterion
	finishIDs []string
	traces    map[string]*artifactcheck.Page
	writes    map[string]artifactVersion
	opaque    uint64
	keys      artifactcheck.Keyboard
	sweeps    artifactcheck.Sweep
	size      string
}

type artifactVersion struct {
	seq    uint64
	digest string
}

func (f *completionEvidence) artifactEvent(ev Event) {
	switch {
	case ev.Kind == "brief" && ev.Brief != nil:
		f.criteria = ev.Brief.Checks
		f.finishIDs = ev.Brief.FinishIDs
		if f.traces == nil {
			f.traces = map[string]*artifactcheck.Page{}
		}
		for _, c := range f.criteria {
			if f.traces[c.ID] == nil {
				f.traces[c.ID] = new(artifactcheck.Page)
			}
		}
	case ev.Kind == "command_started" || ev.Kind == "command_finished" || ev.Kind == "process_started" || ev.Kind == "task_result" || ev.TurnUndo != nil || ev.LSPEditReceipt != nil || ev.Mutation != nil:
		f.opaque = ev.Sequence
		f.keys.Changed()
		if ev.TurnUndo != nil || ev.LSPEditReceipt != nil || ev.Mutation != nil {
			f.sweeps.Changed()
		}
		for _, p := range f.traces {
			*p = artifactcheck.Page{}
		}
	case ev.File != nil && (ev.Kind == "file_write_finished" && ev.File.Outcome != "not_applied" || ev.Kind == "file_write_unobserved"):
		if f.writes == nil {
			f.writes = map[string]artifactVersion{}
		}
		v := artifactVersion{seq: ev.Sequence}
		if ev.File.Outcome == "applied" && ev.File.After != nil {
			v.digest = ev.File.After.SHA256
		}
		f.writes[ev.File.Path] = v
		f.keys.Changed()
		f.sweeps.Changed()
		for _, p := range f.traces {
			*p = artifactcheck.Page{}
		}
	case ev.BrowserRead != nil:
		for _, p := range f.traces {
			*p = artifactcheck.Page{}
		}
	case ev.Kind == "browser_action" && ev.BrowserAction != nil:
		b := ev.BrowserAction
		f.keyboardEvent(b)
		for _, c := range f.criteria {
			if c.Kind == "page" {
				observePromisePage(f.traces[c.ID], c, ev, b)
			}
		}
	}
}

func observePromisePage(p *artifactcheck.Page, c artifactcheck.Criterion, ev Event, b *BrowserAction) {
	switch b.Action {
	case "open":
		if b.Page != nil && c.MatchesPage(b.URL) && b.Server != nil && b.Server.RunID == string(ev.RunID) && b.Server.ProcessID != "" && b.Error == "" && b.Page.Mode == "dev" && b.Page.Settled && b.Page.RequestedURL == b.URL && b.Page.URL == b.URL {
			if origin, port, err := browser.DevTarget(b.URL); err == nil && origin == b.Server.Origin && port == b.Server.Port {
				p.Open(b.URL, b.Page.DocumentSHA256, b.Server.ProcessID)
				return
			}
		}
		*p = artifactcheck.Page{}
	case "act":
		var in struct{ Submit bool }
		_ = json.Unmarshal(b.Arguments, &in)
		if b.Error == "" && b.Act != nil && b.Act.Action == "type" && !in.Submit && p.Preparing(b.URL) {
			return
		}
		p.Act(b.URL, promiseActivation(b, in.Submit) && b.Target.Name == c.Selector)
	case "wait":
		if r := b.Wait; r != nil && r.URL == b.URL && r.Value == c.Expected && (b.Error == "" || !r.Met && r.Limit > 0 && r.ElapsedMS >= r.Limit) {
			p.Wait(b.URL, r.Condition, r.Met, ev.Sequence)
		}
	case "handoff":
		*p = artifactcheck.Page{}
	}
}

func promiseActivation(b *BrowserAction, submit bool) bool {
	return b.Error == "" && b.Act != nil && b.Act.Settled && b.Target != nil && (b.Act.Action == "click" ||
		b.Act.Action == "type" && submit || b.Act.Keyboard != nil && b.Act.Keyboard.Pass)
}

func (f *completionEvidence) keyboardEvent(b *BrowserAction) {
	var in struct {
		Size   string
		Submit bool
	}
	_ = json.Unmarshal(b.Arguments, &in)
	switch {
	case b.Error != "":
	case b.Action == "open" && b.Page != nil:
		f.size = b.Page.View.Size
	case b.Action == "screenshot" || b.Action == "baseline" || b.Action == "motion":
		f.size = cmp.Or(in.Size, f.size)
	case b.Action == "act" && b.Act != nil && b.Act.Keyboard != nil:
		name := b.Act.Ref
		if b.Target != nil && b.Target.Name != "" {
			name = b.Target.Name
		}
		f.keys.Result(name, b.Act.Keyboard.Pass)
	case b.Action == "act" && promiseActivation(b, in.Submit):
		if slices.ContainsFunc(f.criteria, func(c artifactcheck.Criterion) bool {
			return c.Kind == "page" && c.Selector == b.Target.Name && c.MatchesPage(b.URL)
		}) {
			f.keys.Activated(b.Target.Name, f.size)
		}
	}
}

func (f *completionEvidence) sweepEvent(request Request, ev Event) {
	b := ev.BrowserAction
	if ev.Kind != "browser_action" || b == nil || b.Error != "" || !devPages(request) {
		return
	}
	var in struct{ Sweep bool }
	_ = json.Unmarshal(b.Arguments, &in)
	switch {
	case b.Action == "open" && b.Page != nil && (b.Page.Mode == "dev" || b.Page.Mode == "local"):
		f.sweeps.Opened()
	case b.Action == "layout" && in.Sweep && b.Layout != nil:
		f.sweeps.Result("layout", b.Layout.Totals)
	case b.Action == "contrast" && in.Sweep && b.Contrast != nil:
		f.sweeps.Result("contrast", b.Contrast.Totals)
	}
}

func (f *completionEvidence) artifactReceipts() []artifactcheck.Receipt {
	var checks []artifactcheck.Receipt
	for _, c := range f.criteria {
		v := f.writes[c.Target]
		r := artifactcheck.Receipt{ID: c.ID, Target: c.Target, LastWrite: max(v.seq, f.opaque), UnknownSource: f.opaque > v.seq || v.digest == "", Outcome: "unchecked"}
		if f.read != nil && f.ctx != nil && f.ctx.Err() == nil {
			if data, err := f.read(c.Target, 8<<20); err == nil {
				r.Digest = artifactcheck.Digest(data)
				if r.UnknownSource || r.Digest == v.digest {
					if c.Kind == "page" {
						r.Outcome, r.Sequence = f.traces[c.ID].Result(r.Digest, r.LastWrite)
					} else {
						r.Outcome = c.Value(f.ctx, data)
					}
				}
			}
		}
		checks = append(checks, r)
	}
	if f.Kind == looprules.Change && (len(f.writes) > 0 || f.opaque != 0 || len(f.criteria) > 0) {
		for _, id := range f.finishIDs {
			if !slices.ContainsFunc(checks, func(r artifactcheck.Receipt) bool { return r.ID == id }) {
				checks = append(checks, artifactcheck.Receipt{ID: id, Outcome: "unchecked"})
			}
		}
	}
	return checks
}

func (f *completionEvidence) observe(request Request, ev Event, passed bool) {
	f.artifactEvent(ev)
	f.sweepEvent(request, ev)
	rendered := f.page.Observe(ev)
	switch {
	case ev.Kind == "brief" && ev.Brief != nil:
		f.Kind = ev.Brief.Kind
	case ev.Kind == "todo":
		f.Todos = ev.Todo
	case ev.Kind == "completion_verdict" && ev.CompletionVerdict != nil && ev.CompletionVerdict.Repair:
		f.RepairRounds++
	case appliedPath(ev) != "":
		f.WrittenFiles = append(f.WrittenFiles, ev.File.Path)
		f.PassedCheckAfterWrite, f.RenderedAfterWrite = false, false
	case passed:
		f.PassedCheckAfterWrite = true
	case ev.Kind == "command_finished" && ev.Command != nil:
		if r := ev.Command.Receipt; commandPassed(r) && IsCheckCommand(r.Argv) {
			f.PassedCheckAfterWrite = true
		}
	case ev.Kind == "browser_capability" && ev.BrowserCapability != nil:
		f.BrowserAvailable = request.Browser != nil && (request.Browser.Allows("local") || devPages(request)) &&
			ev.BrowserCapability.Executable != "" && ev.BrowserCapability.Error == ""
	case rendered:
		f.RenderedAfterWrite = true
	}
}

func IsCheckCommand(argv []string) bool { return len(agent.CommandKinds(argv)) != 0 }

type RenderedPage struct{ mode string }

func (p *RenderedPage) Observe(ev Event) bool {
	switch {
	case (appliedPath(ev) != "" || ev.Kind == "turn_undo" && ev.TurnUndo != nil && ev.TurnUndo.Commit != "") && p.mode == "local":
		p.mode = ""
	case ev.Kind == "browser_read" && ev.BrowserRead != nil:
		p.mode = ""
		b := ev.BrowserRead
		return b.Operation == "observe" && b.Error == "" && b.Result.Complete
	case ev.Kind == "browser_action" && ev.BrowserAction != nil:
		b := ev.BrowserAction
		if b.Action == "open" {
			p.mode = ""
			if b.Error == "" && b.Page != nil && b.Page.Settled {
				p.mode = b.Page.Mode
			}
		}
		return (p.mode == "local" || p.mode == "dev") && b.Error == "" &&
			(b.Snapshot != nil || b.Text != nil || b.Screenshot != nil || b.Baseline != nil ||
				b.Layout != nil || b.Contrast != nil || b.Motion != nil || b.Act != nil && b.Act.Settled)
	}
	return false
}

func (f *completionEvidence) verdict(audit CompletionAudit, lastTurn bool) *Event {
	f.Checks, f.Keyboard, f.Sweep = f.artifactReceipts(), f.keys.Outcomes(), f.sweeps.Outcomes()
	f.AuditFindings, f.RenameBroken = agent.FindingLines(audit.Findings)
	v := looprules.Complete(f.CompletionFacts)
	if lastTurn {
		v.Repair = false
	}
	ev := &Event{Kind: "completion_verdict", CompletionVerdict: &v}
	if len(v.Gaps) == 0 {
		return ev
	}
	var report strings.Builder
	if v.Repair {
		report.WriteString("[Biv Core] Repair these gaps before finishing. This is engine feedback, not user approval:")
	} else {
		report.WriteString("Completion could not be verified:")
	}
	for _, g := range v.Gaps {
		switch g.Code {
		case "artifact_fail", "artifact_unchecked":
			if !slices.ContainsFunc(f.criteria, func(c artifactcheck.Criterion) bool { return c.ID == g.Detail }) {
				fmt.Fprintf(&report, "\n- Supply the artifact target and observable expectation for finish ID %s.", g.Detail)
			}
			for _, c := range f.criteria {
				if c.ID == g.Detail {
					fmt.Fprintf(&report, "\n- %s: %s (%s, %s): %s. Check the promised value on this artifact after its last change.", c.ID, c.Target, c.Kind, c.Selector, g.Code)
				}
			}
		case "audit_finding":
			fmt.Fprintf(&report, "\n- %s", g.Detail)
		case "open_todo":
			fmt.Fprintf(&report, "\n- Unfinished checklist item: %s", g.Detail)
		case "missing_check":
			report.WriteString("\n- No passing check or rendered observation after the last file change.")
		case "missing_rendered_look":
			fmt.Fprintf(&report, "\n- No rendered observation after the last workspace change (screen file: %s).", g.Detail)
		case "keyboard_fail":
			fmt.Fprintf(&report, "\n- %q does not work with the keyboard alone: make Tab reach it with a visible focus and Enter or Space work it, then try browser_act action keyboard on it again.", g.Detail)
		case "keyboard_unchecked":
			fmt.Fprintf(&report, "\n- Try %q with the keyboard alone after the last change: browser_act action keyboard on its ref, which also counts as the promised interaction.", g.Detail)
		case "sweep_fail":
			fmt.Fprintf(&report, "\n- The last sweep of this run's page found %s: fix it, then sweep again.", g.Detail)
		case "sweep_unchecked":
			report.WriteString("\n- Files changed after the last sweep of this run's page: run browser_layout and browser_contrast with sweep true on it.")
		}
	}
	if v.Repair {
		ev.Message = &provider.Message{Role: provider.User, Content: report.String()}
	} else {
		ev.Text = report.String()
	}
	return ev
}

func (e *Engine) auditWrites(run Run, events []Event, files []agent.FileChanges, baselineSequence uint64) ([]AuditFinding, []string) {
	if len(files) == 0 {
		return nil, nil
	}
	var baseline *Event
	if baselineSequence != 0 && baselineSequence <= uint64(len(events)) && events[baselineSequence-1].Workspace != nil {
		baseline = &events[baselineSequence-1]
	}
	root, err := os.OpenRoot(run.Request.Workspace)
	if err != nil {
		return nil, []string{"open workspace: " + err.Error()}
	}
	defer root.Close()
	var findings []AuditFinding
	var problems []string
	for _, file := range files {
		name := file.Path
		current, err := auditRead(root, name)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				problems = append(problems, name+": "+err.Error())
			}
			continue
		}
		var before []byte
		var covered bool
		if baseline != nil {
			before, covered = baseline.Workspace.File(name)
		}
		findings = append(findings, file.Markers(current, before, covered)...)
	}
	return findings, problems
}

func auditRead(root *os.Root, name string) (string, error) {
	file, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil {
		return "", err
	}
	if len(data) > 1<<20 || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		return "", errors.New("not UTF-8 text of at most 1 MiB")
	}
	return string(data), nil
}

type CompletionAuditError struct {
	Findings []AuditFinding
}

func (err *CompletionAuditError) Error() string {
	parts := make([]string, 0, len(err.Findings))
	for _, finding := range err.Findings {
		where := "final answer"
		if finding.File != "" {
			where = fmt.Sprintf("%s:%d", finding.File, finding.Line)
		}
		parts = append(parts, fmt.Sprintf("%s (%s): %s", where, finding.Kind, finding.Reason))
	}
	return fmt.Sprintf("%v: completion audit found %d problem(s); fix the code or the claim in a new run: %s",
		ErrConflict, len(err.Findings), strings.Join(parts, "; "))
}

func (err *CompletionAuditError) Unwrap() error { return ErrConflict }

func (e *Engine) completionAuditLocked(run Run, review *ReviewRecord) error {
	root := run.ID
	for parent := run.ParentRunID; parent != ""; {
		active := e.runs[parent]
		if active == nil {
			break
		}
		root = parent
		state, _ := active.journal.state()
		parent = state.ParentRunID
	}
	checked := map[string]bool{}
	for _, check := range review.Checks {
		for kind := range agent.CommandKinds(check.Receipt.Argv) {
			checked[kind] = true
		}
	}
	var findings []AuditFinding
	for id, active := range e.runs {
		if id != root && !e.descendantLocked(id, root) {
			continue
		}
		audit, err := active.journal.completionAudit()
		if err != nil {
			return err
		}
		if audit == nil {
			continue
		}
		for _, finding := range audit.Findings {
			if finding.Kind == "unbacked_claim" && (checked[finding.Claim] || finding.Claim == "check") {
				continue
			}
			finding.RunID = id
			findings = append(findings, finding)
		}
	}
	if len(findings) == 0 {
		return nil
	}
	slices.SortFunc(findings, func(a, b AuditFinding) int {
		return strings.Compare(fmt.Sprint(a.RunID, a.File, a.Line, a.Kind), fmt.Sprint(b.RunID, b.File, b.Line, b.Kind))
	})
	return &CompletionAuditError{Findings: findings}
}

func (j *journal) completionAudit() (*CompletionAudit, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.index.audit == 0 {
		return nil, nil
	}
	event, err := j.eventLocked(j.index.audit)
	if err != nil {
		return nil, err
	}
	return event.Audit, nil
}
