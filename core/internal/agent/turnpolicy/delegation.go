package turnpolicy

import (
	"time"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/quota"
)

type HelperBudget struct {
	MaxTasks  int `json:"max_tasks"`
	TaskTurns int `json:"task_turns"`
}

func DelegationBudget(report *quota.Status, model string, now time.Time, stop, maxTurns int, submitted HelperBudget, scale looprules.Scale) HelperBudget {
	most := 4
	switch scale {
	case looprules.SmallChange:
		most = 2
	case looprules.NewProduct:
		most = 6
	}
	tasks := 0
	if report != nil && !report.ObservedAt.After(now) && now.Sub(report.ObservedAt) <= quota.FreshFor {
		for _, w := range report.Windows {
			if !w.Limits(model) || w.ResetAt != nil && !w.ResetAt.After(now) {
				continue
			}
			left := 100 - w.UsedPercent
			band := 1
			switch {
			case left <= float64(stop):
				return HelperBudget{}
			case left >= 50:
				band = most
			case left >= 20:
				band = most / 2
			}
			if tasks == 0 {
				tasks = band
			} else {
				tasks = min(tasks, band)
			}
		}
	}
	turns := 256
	tasks = max(1, tasks)
	if maxTurns > 0 {
		turns = min(turns, maxTurns-1)
	}
	if submitted.TaskTurns > 0 {
		turns = min(turns, submitted.TaskTurns)
	}
	if submitted.MaxTasks > 0 {
		tasks = min(tasks, submitted.MaxTasks)
	}
	return HelperBudget{min(tasks, turns), turns}
}

type ScaledHelpers struct {
	SmallChange int `json:"small_change"`
	NewProduct  int `json:"new_product"`
}

func (s *ScaledHelpers) Cap(admitted int, scale looprules.Scale) int {
	switch {
	case s == nil:
		return admitted
	case scale == looprules.SmallChange:
		return s.SmallChange
	case scale == looprules.NewProduct:
		return s.NewProduct
	}
	return admitted
}

func ReadShare(left, helpers int) int {
	if left <= 0 || helpers <= 0 {
		return 0
	}
	return left / (helpers + 1)
}
