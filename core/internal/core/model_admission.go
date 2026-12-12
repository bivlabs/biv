package core

import (
	"context"

	"github.com/bivlabs/biv/core/internal/agent/scheduling"
	"github.com/bivlabs/biv/core/internal/core/admission"
	"github.com/bivlabs/biv/core/internal/provider"
)

type ModelConcurrency = scheduling.ModelConcurrency
type ModelCall = scheduling.ModelCall
type ModelWait = scheduling.ModelWait
type ScheduledModelCall = scheduling.ScheduledModelCall
type ModelSchedulerSnapshot = scheduling.ModelSchedulerSnapshot

var ErrModelQueueFull = scheduling.ErrModelQueueFull

func (e *Engine) admitModel(ctx context.Context, j *journal, request Request, purpose string) (ModelCall, func(), error) {
	call := ModelCall{Workspace: request.Workspace, Provider: request.Provider, Auth: request.Auth,
		BindingID: request.AuthBindingID, Purpose: purpose}
	var note func(ModelWait) error
	if j != nil {
		run, _ := j.state()
		call.RunID = run.ID
		note = func(wait ModelWait) error {
			return j.append(Event{Kind: "model_wait", ModelWait: &wait})
		}
	}
	release, err := e.scheduler.Acquire(ctx, call, note)
	return call, release, err
}

func (e *Engine) modelBackoff(call ModelCall, err error) {
	failure := provider.Classify(err)
	if failure.Retryable && failure.HasDelay && failure.Delay > 0 {
		e.scheduler.DeferRoute(call, failure.Delay)
	}
}

func (e *Engine) ModelScheduling(workspace string) ModelSchedulerSnapshot {
	snapshot := e.scheduler.Snapshot(workspace)
	processes, _ := e.Processes.Scheduling(workspace)
	lsp, _ := e.LSP.Scheduling(workspace)
	browser, _ := e.Browser.Scheduling(workspace)
	snapshot.Resources = map[string]admission.Snapshot{
		"processes": processes, "lsp": lsp, "browser": browser,
	}
	return snapshot
}
