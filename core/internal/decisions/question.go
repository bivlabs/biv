package decisions

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/runstate"
	"github.com/bivlabs/biv/core/protocol"
)

const MaxQuestions = 64

const BriefCheck = "brief_check"

var safeID = regexp.MustCompile(runstate.IDPattern)

type QuestionOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

type QuestionSpec struct {
	Title       string           `json:"title"`
	Prompt      string           `json:"prompt"`
	Options     []QuestionOption `json:"options,omitempty"`
	MultiSelect bool             `json:"multi_select"`
	Required    bool             `json:"required"`
}

func (q QuestionSpec) Validate() error {
	if strings.TrimSpace(q.Title) == "" || len(q.Title) > 120 ||
		strings.TrimSpace(q.Prompt) == "" || len(q.Prompt) > 8192 || len(q.Options) > 12 {
		return fmt.Errorf("%w: question needs a title (1..120 bytes), prompt (1..8192) and at most twelve options", runstate.ErrInvalid)
	}
	seen := map[string]bool{}
	for _, option := range q.Options {
		if !safeID.MatchString(option.ID) || seen[option.ID] ||
			strings.TrimSpace(option.Label) == "" || len(option.Label) > 120 || len(option.Description) > 2048 {
			return fmt.Errorf("%w: question options require unique IDs and bounded labels/descriptions", runstate.ErrInvalid)
		}
		seen[option.ID] = true
	}
	return nil
}

type QuestionRequest struct {
	ID         string               `json:"id"`
	ToolCallID string               `json:"tool_call_id"`
	ChoiceID   string               `json:"choice_id,omitempty"`
	Purpose    string               `json:"purpose,omitempty"`
	Spec       QuestionSpec         `json:"spec"`
	SHA256     string               `json:"sha256"`
	Private    *protocol.PrivateAsk `json:"private,omitempty"`
}

type Assumption struct {
	ChoiceID string `json:"choice_id"`
	OptionID string `json:"option_id"`
}

func QuestionDigest(runID runstate.RunID, callID string, spec QuestionSpec, private *protocol.PrivateAsk) (string, error) {
	bound, err := json.Marshal(struct {
		RunID      runstate.RunID       `json:"run_id"`
		ToolCallID string               `json:"tool_call_id"`
		Spec       QuestionSpec         `json:"spec"`
		Private    *protocol.PrivateAsk `json:"private,omitempty"`
	}{runID, callID, spec, private})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(bound)), nil
}

type QuestionAnswer struct {
	RequestID         string   `json:"request_id"`
	QuestionID        string   `json:"question_id"`
	RequestedSequence uint64   `json:"requested_sequence"`
	SHA256            string   `json:"sha256"`
	Choices           []string `json:"choices,omitempty"`
	Text              string   `json:"text,omitempty"`
	Skipped           bool     `json:"skipped,omitempty"`
	Given             bool     `json:"given,omitempty"`
}

func (a QuestionAnswer) Validate() error {
	hash, err := hex.DecodeString(a.SHA256)
	if !safeID.MatchString(a.RequestID) || !safeID.MatchString(a.QuestionID) ||
		a.RequestedSequence == 0 || err != nil || len(hash) != 32 || len(a.Text) > 16384 || len(a.Choices) > 12 {
		return fmt.Errorf("%w: answer requires exact question identity, sequence, digest and bounded input", runstate.ErrInvalid)
	}
	if a.Skipped || a.Given {
		if len(a.Choices) != 0 || a.Text != "" || a.Skipped && a.Given {
			return fmt.Errorf("%w: a skipped or private answer cannot include an answer", runstate.ErrInvalid)
		}
	} else if len(a.Choices) == 0 && strings.TrimSpace(a.Text) == "" {
		return fmt.Errorf("%w: choose an option or enter an answer", runstate.ErrInvalid)
	}
	seen := map[string]bool{}
	for _, id := range a.Choices {
		if !safeID.MatchString(id) || seen[id] {
			return fmt.Errorf("%w: answer choices must be unique option IDs", runstate.ErrInvalid)
		}
		seen[id] = true
	}
	return nil
}

func (a QuestionAnswer) Matches(q QuestionSpec) error {
	if a.Skipped && q.Required {
		return fmt.Errorf("%w: a required question cannot be skipped", runstate.ErrInvalid)
	}
	if !q.MultiSelect && len(a.Choices) > 1 {
		return fmt.Errorf("%w: this question accepts one choice", runstate.ErrInvalid)
	}
	for _, id := range a.Choices {
		if !slices.ContainsFunc(q.Options, func(option QuestionOption) bool { return option.ID == id }) {
			return fmt.Errorf("%w: answer refers to an option outside this question", runstate.ErrInvalid)
		}
	}
	return nil
}

func (a QuestionAnswer) MatchesInterview(q QuestionSpec) error {
	q.Required = false
	return a.Matches(q)
}
