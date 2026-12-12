package processes

import (
	"slices"

	"github.com/bivlabs/biv/core/internal/execenv"
)

func (record Record) snapshot() Record {
	record.Owner.ExecutionPath = execenv.Clone(record.Owner.ExecutionPath)
	record.ExecutionPath = execenv.Clone(record.ExecutionPath)
	record.Request.Argv = slices.Clone(record.Request.Argv)
	if record.ExitCode != nil {
		code := *record.ExitCode
		record.ExitCode = &code
	}
	return record
}
