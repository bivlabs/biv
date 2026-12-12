package memory

import (
	"cmp"
	"slices"
	"time"
)

type UserModelFact struct {
	Scope, Workspace, UID                           string
	SourceRevision                                  uint64
	Type, State, ConfidenceKind, ReviewDue, Expires string
}

func factFor(r Record) (UserModelFact, bool) {
	c := r.Change
	m := c.Metadata
	if !m.Typed() {
		return UserModelFact{}, false
	}
	state, confidence := m.State, m.Kind
	switch {
	case c.Erase:
		state = "erased"
	case m.Forgotten:
		state = "forgotten"
	case c.Retract:
		state = "retracted"
	}
	if m.Presumed() {
		confidence = "presumed"
	}
	date := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.Format(time.RFC3339Nano)
	}
	return UserModelFact{c.Scope, c.Workspace, m.UID, r.Revision, m.Type, state, confidence, date(m.ReviewDueAt), date(m.ExpiresAt)}, true
}

func UserModelAt(records []Record, revision uint64) []UserModelFact {
	facts := map[[3]string]UserModelFact{}
	for _, r := range records {
		if r.Revision > revision {
			break
		}
		if f, ok := factFor(r); ok {
			facts[[3]string{f.Scope, f.Workspace, f.UID}] = f
		}
	}
	out := make([]UserModelFact, 0, len(facts))
	for _, f := range facts {
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b UserModelFact) int {
		return cmp.Or(cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.Workspace, b.Workspace), cmp.Compare(a.UID, b.UID))
	})
	return out
}
