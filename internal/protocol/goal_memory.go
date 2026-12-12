package protocol

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const GoalMemoryReflectionPurpose = "memory_reflection"

type GoalMemoryTarget struct {
	MemoryKey
	Revision uint64 `json:"revision"`
	SHA256   string `json:"sha256"`
}

type GoalReflectOperation struct {
	Request Request            `json:"request"`
	Targets []GoalMemoryTarget `json:"targets"`
	Sources []MemorySource     `json:"sources"`
	AAR     bool               `json:"aar,omitempty"`
}

type GoalMemoryChange struct {
	MemoryKey
	ExpectedRevision uint64          `json:"expected_revision"`
	Content          string          `json:"content,omitempty"`
	Retract          bool            `json:"retract,omitempty"`
	Metadata         *MemoryMetadata `json:"metadata"`
}

type GoalMemoryProposal struct {
	Version int                `json:"version"`
	Changes []GoalMemoryChange `json:"changes"`
}

type GoalRememberOperation struct {
	ReflectionRunID string               `json:"reflection_run_id"`
	Source          GoalReceiptReference `json:"source"`
	Changes         []GoalMemoryChange   `json:"changes"`
}

type GoalMemoryItem struct {
	MemoryKey
	RequestID string `json:"request_id"`
	State     string `json:"state"`
	Status    string `json:"status,omitempty"`
	Revision  uint64 `json:"revision,omitempty"`
	Error     string `json:"error,omitempty"`
}

type GoalMemoryReport struct {
	State                 string                `json:"state"`
	Reason                string                `json:"reason,omitempty"`
	ReflectionOperationID string                `json:"reflection_operation_id,omitempty"`
	ReflectionRunID       string                `json:"reflection_run_id,omitempty"`
	OperationID           string                `json:"operation_id,omitempty"`
	PolicySHA256          string                `json:"policy_sha256,omitempty"`
	Items                 []GoalMemoryItem      `json:"items,omitempty"`
	AAR                   *GoalAAR              `json:"aar,omitempty"`
	Counts                *MemoryDecisionCounts `json:"counts,omitempty"`
}

type GoalAAR struct {
	Intended       string `json:"intended"`
	Happened       string `json:"happened"`
	Why            string `json:"why"`
	SustainImprove string `json:"sustain_improve"`
}

type GoalAARHold struct {
	Reason            string               `json:"reason"`
	Stage             string               `json:"stage"`
	IssuedAt          uint64               `json:"issued_at"`
	ExpectedKind      string               `json:"expected_kind"`
	PreviousOperation string               `json:"previous_operation,omitempty"`
	SavedResult       *GoalOperationResult `json:"saved_result,omitempty"`
	SavedDefinition   *IntentReference     `json:"saved_definition,omitempty"`
}

func GoalAARLine(report *GoalMemoryReport) string {
	if report == nil || report.AAR == nil || report.Counts == nil || report.Counts.Self == nil {
		return ""
	}
	var words []string
	for _, side := range []struct {
		name string
		n    int
	}{{SelfSustain, report.Counts.Self.Sustain}, {SelfImprove, report.Counts.Self.Improve}} {
		if side.n > 0 {
			words = append(words, side.name+" "+strconv.Itoa(side.n))
		}
	}
	if len(words) == 0 {
		return ""
	}
	return "AAR · " + strings.Join(words, " · ")
}

func ParseGoalMemoryProposal(text string) (GoalMemoryProposal, error) {
	var proposal GoalMemoryProposal
	if len(text) > 64<<10 || !utf8.ValidString(text) {
		return proposal, fmt.Errorf("%w: memory proposal exceeds 64 KiB or is not UTF-8", ErrInvalid)
	}
	if err := DecodeGoalJSON([]byte(text), &proposal); err != nil {
		return proposal, err
	}
	if proposal.Version != 1 || proposal.Changes == nil || len(proposal.Changes) > 8 {
		return proposal, fmt.Errorf("%w: memory proposal needs version 1 and zero to eight changes", ErrInvalid)
	}
	seen, contentBytes := map[MemoryKey]bool{}, 0
	for _, change := range proposal.Changes {
		contentBytes += len(change.Content)
		if change.Metadata == nil || seen[change.MemoryKey] || contentBytes > 16<<10 {
			return proposal, fmt.Errorf("%w: memory metadata, distinct keys or content bound", ErrInvalid)
		}
		seen[change.MemoryKey] = true
		input := MemoryChange{MemoryKey: change.MemoryKey, RequestID: "proposal",
			ExpectedRevision: change.ExpectedRevision, Content: change.Content, Retract: change.Retract, Metadata: change.Metadata}
		if err := input.Validate(); err != nil {
			return proposal, err
		}
	}
	return proposal, nil
}
