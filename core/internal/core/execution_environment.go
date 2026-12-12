package core

import (
	"errors"
	"fmt"

	"github.com/bivlabs/biv/core/internal/execenv"
)

func (e *Engine) executionPathLocked(request Request, origin *taskOrigin) (*string, error) {
	var source *Run
	switch {
	case origin != nil:
		source = &origin.parent
	case request.Goal != nil && request.Goal.CheckOf != "":
		if active := e.runs[request.Goal.CheckOf]; active != nil {
			run, _ := active.journal.state()
			source = &run
		}
	case request.Fork != nil:
		if active := e.runs[request.Fork.RunID]; active != nil {
			run, _ := active.journal.state()
			source = &run
		}
	}
	path := request.ExecutionPath
	if source != nil && source.ExecutionPath != nil {
		if path != nil && !execenv.Equal(path, source.ExecutionPath) {
			return nil, fmt.Errorf("%w: execution_path differs from the originating run", ErrConflict)
		}
		path = source.ExecutionPath
	} else if path == nil && request.SessionID != "" && request.Reminder == nil {
		var latest *Run
		for _, active := range e.runs {
			run, _ := active.journal.state()
			if run.SessionID == request.SessionID && (latest == nil || run.SessionIndex > latest.SessionIndex) {
				latest = &run
			}
		}
		if latest != nil {
			path = latest.ExecutionPath
		}
	}
	snapshot := execenv.RunSnapshot(path, e.config.Directory, e.config.SystemPython)
	if err := execenv.Validate(snapshot); err != nil {
		return nil, errors.Join(ErrInvalid, err)
	}
	return snapshot, nil
}
