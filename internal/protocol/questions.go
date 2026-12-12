package protocol

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
)

func DecodeQuestion(event Event) (QuestionRequest, error) {
	var fields struct {
		Question *QuestionRequest `json:"question"`
	}
	if json.Unmarshal(event.raw, &fields) != nil || event.Kind != "question_requested" || fields.Question == nil {
		return QuestionRequest{}, fmt.Errorf("%w: missing structured question", ErrProtocol)
	}
	q := *fields.Question
	if ValidateID(q.ID) != nil || q.ToolCallID == "" || q.Spec.Validate() != nil {
		return QuestionRequest{}, fmt.Errorf("%w: invalid question identity or fields", ErrProtocol)
	}
	var original struct {
		Question struct {
			Spec json.RawMessage `json:"spec"`
		} `json:"question"`
	}
	if err := json.Unmarshal(event.raw, &original); err != nil {
		return QuestionRequest{}, err
	}
	bound, err := json.Marshal(struct {
		RunID      string          `json:"run_id"`
		ToolCallID string          `json:"tool_call_id"`
		Spec       json.RawMessage `json:"spec"`
	}{event.RunID, q.ToolCallID, original.Question.Spec})
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(bound)) != q.SHA256 {
		return QuestionRequest{}, fmt.Errorf("%w: question digest differs from the original request", ErrProtocol)
	}
	return q, nil
}

func DecodeQuestionAnswer(event Event) (QuestionAnswer, error) {
	var fields struct {
		Answer *QuestionAnswer `json:"answer"`
	}
	if json.Unmarshal(event.raw, &fields) != nil || event.Kind != "question_answered" ||
		fields.Answer == nil || fields.Answer.Validate() != nil || fields.Answer.RequestedSequence >= event.Sequence {
		return QuestionAnswer{}, fmt.Errorf("%w: invalid question answer receipt", ErrProtocol)
	}
	return *fields.Answer, nil
}

type Question struct {
	ID        string          `json:"id"`
	RunID     string          `json:"run_id"`
	State     string          `json:"state"`
	Requested Event           `json:"requested"`
	Answered  *Event          `json:"answered,omitempty"`
	Input     QuestionRequest `json:"-"`
	raw       json.RawMessage
}

func (q *Question) UnmarshalJSON(data []byte) error {
	type fields Question
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: question: %v", ErrProtocol, err)
	}
	input, err := DecodeQuestion(value.Requested)
	if err != nil {
		return err
	}
	if value.ID != input.ID || value.RunID != value.Requested.RunID {
		return fmt.Errorf("%w: question record identity mismatch", ErrProtocol)
	}
	switch value.State {
	case "pending", "expired":
		if value.Answered != nil {
			return fmt.Errorf("%w: unanswered question has an answer", ErrProtocol)
		}
	case "answered", "skipped":
		if value.Answered == nil {
			return fmt.Errorf("%w: answered question lacks its event", ErrProtocol)
		}
		answer, err := DecodeQuestionAnswer(*value.Answered)
		if err != nil || answer.Matches(input.Spec) != nil || value.Answered.RunID != value.RunID ||
			answer.QuestionID != value.ID || answer.RequestedSequence != value.Requested.Sequence ||
			answer.SHA256 != input.SHA256 || answer.Skipped != (value.State == "skipped") {
			return fmt.Errorf("%w: question answer differs from request", ErrProtocol)
		}
	default:
		return fmt.Errorf("%w: invalid question state", ErrProtocol)
	}
	*q = Question(value)
	q.Input, q.raw = input, append(json.RawMessage(nil), data...)
	return nil
}

func (q Question) MarshalJSON() ([]byte, error) {
	if len(q.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original question receipt", ErrProtocol)
	}
	return q.raw, nil
}
