package core

import (
	"slices"

	"github.com/bivlabs/biv/core/internal/goals/recovery"
)

func (r *workResolution) fileEffect(run Run, event Event, files *recoveryInspection, scan *recoveryRunScan, fileEnds map[string]Event, fileStates map[uint64]bool) {
	beforeLimits := len(files.record.Review.Unconfirmed)
	var openStart *recoveryFileEffect
	if event.File != nil {
		if start := scan.starts[event.File.StartedSequence]; start != nil && !start.finished {
			openStart = start
		}
	}
	files.file(scan, event)
	if event.Kind == "file_write_finished" && event.File != nil {
		file := event.File
		if file.Outcome == "unknown" && len(files.record.Review.Unconfirmed) == beforeLimits+1 {
			start := scan.starts[file.StartedSequence]
			prior, known := files.files[file.Path]
			if start != nil && start == openStart && start.finished && start.call.closed == 1 &&
				file.StartedSequence < event.Sequence && file.ToolCallID == start.evidence.ToolCallID &&
				file.Path == start.evidence.Path && recovery.SameEntries(file.Before, start.evidence.Before) &&
				file.Before != nil && file.After != nil &&
				file.Before.Path == file.Path && file.After.Path == file.Path &&
				recovery.SameFile(file.Before, *file.Before) && recovery.SameFile(file.After, *file.After) &&
				!recovery.SameEntries(file.Before, file.After) && (!known ||
				prior.Fact.FinishedSequence < file.StartedSequence && recovery.SameEntries(prior.After, file.Before)) {
				files.files[file.Path] = goalRecoveryFile{Fact: GoalRecoveryFact{
					RunID: run.ID, Path: file.Path, StartedSequence: file.StartedSequence,
					FinishedSequence: event.Sequence}, After: file.After}
				fileStates[event.Sequence] = true
			}
		}
		if previous, ok := fileEnds[file.Path]; ok && file.Outcome == "applied" &&
			len(files.record.Review.Unconfirmed) == beforeLimits &&
			previous.Sequence < file.StartedSequence && recovery.SameEntries(previous.File.After, file.Before) {
			if previous.File.Outcome == "not_applied" &&
				recovery.SameEntries(previous.File.Before, previous.File.After) {
				r.repair("file_state", previous, event)
			} else if fileStates[previous.Sequence] {
				removed := false
				files.record.Review.Unconfirmed = slices.DeleteFunc(files.record.Review.Unconfirmed, func(limit GoalRecoveryLimit) bool {
					if limit.RunID == run.ID && limit.Sequence == previous.Sequence && limit.Path == file.Path {
						removed = true
						return true
					}
					return false
				})
				if removed {
					r.repair("file_state", previous, event)
				}
			}
		}
		fileEnds[file.Path] = event
	}
}
