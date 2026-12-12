package rules

import (
	"fmt"
	"regexp"
	"slices"

	"github.com/bivlabs/biv/core/internal/runstate"
)

var safeID = regexp.MustCompile(runstate.IDPattern)

const MaxMemorySourceBatch = 2048

type EventReference struct {
	RunID    runstate.RunID `json:"run_id"`
	Sequence uint64         `json:"sequence"`
}

type Extraction struct {
	SessionID runstate.SessionID `json:"session_id"`
	Sources   []EventReference   `json:"sources"`
}

func (extraction *Extraction) Clone() *Extraction {
	if extraction == nil {
		return nil
	}
	copy := *extraction
	copy.Sources = slices.Clone(extraction.Sources)
	return &copy
}

func (extraction Extraction) Validate() error {
	if !safeID.MatchString(string(extraction.SessionID)) || len(extraction.Sources) == 0 ||
		len(extraction.Sources) > MaxMemorySourceBatch {
		return fmt.Errorf("%w: memory extraction needs a session and 1 to 2048 source references", runstate.ErrInvalid)
	}
	seen := make(map[EventReference]bool, len(extraction.Sources))
	for _, source := range extraction.Sources {
		if !safeID.MatchString(string(source.RunID)) || source.Sequence == 0 || seen[source] {
			return fmt.Errorf("%w: invalid or repeated memory source reference", runstate.ErrInvalid)
		}
		seen[source] = true
	}
	return nil
}
