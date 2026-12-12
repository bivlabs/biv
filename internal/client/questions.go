package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) Questions(ctx context.Context, id string) ([]protocol.Question, error) {
	if err := protocol.ValidateID(id); err != nil {
		return nil, err
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/runs/"+id+"/questions", nil)
	if err != nil {
		return nil, err
	}
	var list []protocol.Question
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	pending := 0
	for _, question := range list {
		if question.RunID != id || seen[question.ID] {
			return nil, fmt.Errorf("%w: question belongs to another run or is duplicated", protocol.ErrProtocol)
		}
		seen[question.ID] = true
		if question.State == "pending" {
			pending++
		}
	}
	if len(list) > 64 || pending > 1 {
		return nil, fmt.Errorf("%w: question count exceeds the sequential run contract", protocol.ErrProtocol)
	}
	return list, nil
}

func (c *Client) AnswerQuestion(ctx context.Context, id string, input protocol.QuestionAnswer) (protocol.Event, error) {
	input.Choices = append([]string(nil), input.Choices...)
	if err := protocol.ValidateID(id); err != nil {
		return protocol.Event{}, err
	}
	if err := input.Validate(); err != nil {
		return protocol.Event{}, err
	}
	body, err := json.Marshal(input)
	if err != nil {
		return protocol.Event{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/runs/"+id+"/answers", body)
	if err != nil {
		return protocol.Event{}, err
	}
	var event protocol.Event
	if err := json.Unmarshal(data, &event); err != nil {
		return protocol.Event{}, err
	}
	answer, err := protocol.DecodeQuestionAnswer(event)
	if err != nil {
		return protocol.Event{}, err
	}
	if event.RunID != id || !reflect.DeepEqual(answer, input) {
		return protocol.Event{}, fmt.Errorf("%w: question receipt differs from submitted answer", protocol.ErrProtocol)
	}
	return event, nil
}
