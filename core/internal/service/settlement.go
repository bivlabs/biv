package service

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

type Settlement struct {
	Receipt  protocol.RunReceipt
	Children []ChildEnding
	Usage    protocol.UsageSplit
}

type ChildEnding struct {
	ID, Parent        core.RunID
	State             core.State
	Terminal, Adopted uint64
}

func FinalReceipt(ctx context.Context, engine *core.Engine, root core.RunID) (*Settlement, error) {
	tree, err := engine.Tasks(root)
	if err != nil {
		return nil, err
	}
	if tree.RootRunID != root {
		return nil, core.ErrInvalid
	}
	for _, task := range tree.Tasks {
		switch task.State {
		case core.Completed, core.Failed, core.Cancelled, core.Interrupted:
		default:
			return nil, nil
		}
	}
	if len(tree.Tasks) != 1+tree.ReservedTasks {
		return nil, core.ErrConflict
	}
	facts := make(map[core.RunID]*settledRun, len(tree.Tasks))
	paths := map[string]bool{}
	var result Settlement
	for _, task := range tree.Tasks {
		f := &settledRun{adoptions: map[core.RunID]adoption{}}
		for pos := uint64(0); pos < task.Sequence && f.end == nil; {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			_, batch, _, err := engine.EventBatch(task.ID, pos)
			if err != nil {
				return nil, err
			}
			if len(batch) == 0 {
				return nil, core.ErrConflict
			}
			for _, ev := range batch {
				pos = ev.Sequence
				f.observe(ev, paths)
				if f.end != nil || pos == task.Sequence {
					break
				}
			}
		}
		if f.end == nil || f.end.State != task.State || f.end.ID != task.ID {
			return nil, core.ErrConflict
		}
		facts[task.ID] = f
		result.Receipt.Checks = append(result.Receipt.Checks, f.currentChecks()...)
	}
	for _, task := range tree.Tasks {
		if task.ID == root {
			continue
		}
		child, parent := facts[task.ID], facts[task.ParentRunID]
		if parent == nil {
			return nil, core.ErrConflict
		}
		a, ok := parent.adoptions[task.ID]
		if ok && (a.terminal < child.end.Sequence || a.state != task.State) || !ok && parent.end.State == core.Completed {
			return nil, core.ErrConflict
		}
		result.Children = append(result.Children, ChildEnding{task.ID, task.ParentRunID, task.State, child.end.Sequence, a.at})
	}
	result.Receipt.Changes = slices.Sorted(maps.Keys(paths))
	facts[root].finish(&result.Receipt)
	if result.Usage, err = core.TreeUsage(engine, tree); err != nil {
		return nil, err
	}
	return &result, nil
}

type adoption struct {
	state        core.State
	terminal, at uint64
}

type settledRun struct {
	end         *core.Run
	report      string
	usage       []protocol.PlanUsage
	view        *present.Run
	candidate   protocol.ItemID
	disposition string
	adoptions   map[core.RunID]adoption
	receiptEvidence
}

func (f *settledRun) observe(ev core.Event, paths map[string]bool) {
	if ev.Redaction != nil {
		f.report = ""
		f.candidate = ""
		return
	}
	switch ev.Kind {
	case "state":
		if f.view == nil && ev.Run != nil && ev.Run.Request.Loop.Version == 1 {
			f.view = present.NewRun(present.LiveLanguage(*ev.Run, present.English), nil)
		}
		if ev.Run != nil && ev.Run.State != core.Running {
			f.end = ev.Run
		}
	case "task_result":
		if t := ev.TaskResult; t != nil && t.Run.ParentRunID == ev.RunID {
			f.adoptions[t.Run.ID] = adoption{t.Run.State, t.Run.Sequence, ev.Sequence}
		}
		f.report = ""
		f.candidate = ""
	case "model_request", "instruction_applied":
		f.report = ""
		f.candidate = ""
	case "message":
		if m := ev.Message; m != nil && m.Role == provider.Assistant {
			f.report = ""
			f.candidate = ""
			if len(m.ToolCalls) == 0 {
				if f.view == nil {
					f.report = m.Content
				} else {
					f.candidate = protocol.ItemID(string(ev.RunID) + ":" + strconv.FormatUint(ev.Sequence, 10))
				}
			}
		}
	case "completion_audit":
		if ev.Audit != nil && ev.Audit.WorkDisposition != nil {
			f.disposition = ev.Audit.WorkDisposition.Kind
		}
	}
	if f.view != nil {
		for _, c := range f.view.Apply(ev) {
			if c.Kind == present.ItemCompleted && c.Item.Detail != nil && c.Item.Detail.Evidence != nil && len(c.Item.Detail.Evidence.Usage) > 0 {
				f.usage = c.Item.Detail.Evidence.Usage
			}
			if c.Kind == present.ItemCompleted && c.Item.ID == f.candidate && !c.Item.Superseded {
				f.report = c.Item.Text
			}
		}
	}
	f.receiptEvidence.observe(ev, paths)
}

func (f *settledRun) finish(r *protocol.RunReceipt) {
	r.PlanUse = f.usage
	if f.view != nil {
		r.Route = present.RouteOf(f.view)
	}
	switch f.end.State {
	case core.Cancelled, core.Interrupted:
		r.Outcome, r.Reason = protocol.RunCancelled, string(f.end.State)
		if failure := f.end.Failure; failure != nil && failure.Category == turnpolicy.Restarted {
			r.Reason = failure.Category
		}
	case core.Failed:
		r.Outcome = protocol.RunFailed
		if failure := f.end.Failure; failure != nil {
			r.Reason = failure.Category
			switch {
			case failure.Outcome == "denied":
				r.Outcome = protocol.RunDenied
			case failure.Outcome == "limit" || failure.Limit != nil || failure.FailureReason == "plan_window_used":
				r.Outcome = protocol.RunLimit
			}
		}
	case core.Completed:
		r.Outcome, r.Report = protocol.RunDone, f.report
		switch {
		case strings.TrimSpace(r.Report) == "":
			r.Outcome = protocol.RunEmpty
		case f.disposition == "partial" || f.disposition == "deferred" || f.disposition == "blocked":
			r.Reason = "work_remaining"
			if len(r.Changes) == 0 && len(r.Checks) == 0 {
				r.Reason = "prepared_handoff"
			}
		case len(r.Changes) == 0 && len(r.Checks) == 0:
			r.Reason = "report_only"
		}
	}
}
