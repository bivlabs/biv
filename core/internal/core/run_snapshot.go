package core

import (
	"slices"

	"github.com/bivlabs/biv/core/internal/execenv"
	"github.com/bivlabs/biv/core/internal/skills"
)

func snapshotRun(run Run) Run {
	if run.DeadlineAt != nil {
		deadline := *run.DeadlineAt
		run.DeadlineAt = &deadline
	}
	if f := run.Failure; f != nil && f.Impact != "" {
		copy := *f
		copy.NextChoices = slices.Clone(copy.NextChoices)
		run.Failure = &copy
	}
	if run.Progress != nil {
		copy := *run.Progress
		copy.Done = slices.Clone(copy.Done)
		copy.Checks = slices.Clone(copy.Checks)
		run.Progress = &copy
	}
	if b := run.SubmittedHelperBudget; b != nil {
		copy := *b
		run.SubmittedHelperBudget = &copy
	}
	run.Request.WorkDisposition = run.Request.WorkDisposition.clone()
	if run.Request.AutoSkills != nil {
		run.Request.Skills = append([]skills.Ref(nil), run.Request.Skills...)
	}
	run.Request.AutoSkills = cloneAutoSkills(run.Request.AutoSkills)
	run.Request.ExecutionPath = execenv.Clone(run.Request.ExecutionPath)
	run.Request.MemoryExtraction = run.Request.MemoryExtraction.Clone()
	run.ExecutionPath = execenv.Clone(run.ExecutionPath)
	return run
}
