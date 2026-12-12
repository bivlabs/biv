package memory

import "slices"

func ProtectListedNote(c *ExtractionChange, current Entry, members []Entry, sources []Source) bool {
	listed := func(e Entry) bool {
		return e.Metadata.Typed() && e.Metadata.Type != "handoff" && !e.Metadata.SelfLesson()
	}
	if c.Op == "merge" {
		return !slices.ContainsFunc(members, listed)
	}
	if !listed(current) {
		return true
	}
	prior := current.Metadata
	switch c.Op {
	case "retract":
		return c.Subject == "" && prior.Presumption != nil && (prior.State == "held" || prior.State == "active" && prior.Presumed()) &&
			slices.ContainsFunc(sources, func(s Source) bool {
				return s.Speaker == "owner" && s.Quote != "" && !slices.Contains(prior.Sources, s)
			})
	case "revise":
		if c.Subject == "self" {
			return false
		}
		held, inUse := prior.State == "held" && prior.Presumption != nil, prior.State == "active" && prior.Presumed()
		if held && c.Kind == "inferred" || (held || inUse) && c.Kind == "explicit" {
			return true
		}
		c.Unresolved = true
	}
	return true
}
