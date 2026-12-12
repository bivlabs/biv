package activation

import (
	"fmt"
	"math"
	"time"
)

type Note struct {
	Kind   NoteKind
	Count  int
	Reason string
}

type NoteKind int

const (
	NoteUpdated NoteKind = iota + 1
	NoteUpdateWaits
	NoteConnectionEnds
	NoteConnectionEnded
)

func (n Note) String() string {
	var s string
	switch n.Kind {
	case NoteUpdated:
		s = "Biv has been updated to the latest version."
	case NoteUpdateWaits:
		s = fmt.Sprintf("update waits for %d running tasks", n.Count)
	case NoteConnectionEnded:
		s = "connection ended · biv setup"
	case NoteConnectionEnds:
		s = fmt.Sprintf("connection ends in %d days · biv setup", n.Count)
		if n.Count == 1 {
			s = "connection ends in 1 day · biv setup"
		}
	}
	if n.Reason != "" {
		s += " · " + n.Reason
	}
	return s
}

func endsIn(left time.Duration) Note {
	if left <= 0 {
		return Note{Kind: NoteConnectionEnded}
	}
	return Note{Kind: NoteConnectionEnds, Count: int(math.Ceil(left.Hours() / 24))}
}
