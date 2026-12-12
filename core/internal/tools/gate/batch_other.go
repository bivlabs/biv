//go:build !darwin

package gate

import (
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

func BindBatch[I any](base registry.Snapshot[I, tools.Assessment], _ tools.Executor, _ tools.BatchTrash, _ protocol.Attendance) (registry.Snapshot[I, tools.Assessment], func(Gate) Gate, error) {
	return base, nil, nil
}
