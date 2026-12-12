package present

import (
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/protocol"
)

type ArtifactFact struct {
	ID, Target, Digest string
	Status             protocol.CheckStatus
}

type VerdictFacts struct {
	Repair bool
	Checks []ArtifactFact
}

func ReduceVerdict(ev core.Event) VerdictFacts {
	v := ev.CompletionVerdict
	if v == nil {
		return VerdictFacts{}
	}
	facts := VerdictFacts{Repair: v.Repair}
	for _, c := range v.Checks {
		status := protocol.CheckUnchecked
		if c.LastWrite == 0 || c.Sequence > c.LastWrite {
			switch c.Outcome {
			case "pass":
				status = protocol.CheckPassed
			case "fail":
				status = protocol.CheckFailed
			}
		}
		facts.Checks = append(facts.Checks, ArtifactFact{c.ID, c.Target, c.Digest, status})
	}
	return facts
}
