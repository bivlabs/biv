package extbind

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"

	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/mcpclient"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

type elicitor struct {
	scope  extport.Scope
	callID string
}

func (e elicitor) Elicit(ctx context.Context, q mcpclient.Question) (*string, error) {
	if e.scope.Unattended {
		return nil, announce(e.scope, protocol.ExtensionNotice{Event: "unattended_question", Name: q.Server, CallID: e.callID})
	}
	spec := decisions.QuestionSpec{Title: cmp.Or(q.Title, q.Server), Prompt: q.Message}
	if q.Description != "" {
		spec.Prompt += "\n" + q.Description
	}
	for i, c := range q.Choices {
		spec.Options = append(spec.Options, decisions.QuestionOption{ID: fmt.Sprintf("choice-%d", i+1), Label: cmp.Or(c.Label, c.Value)})
	}
	if err := spec.Validate(); err != nil {
		return nil, announce(e.scope, protocol.ExtensionNotice{Event: "unsupported_question", Name: q.Server, CallID: e.callID})
	}
	args, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	raw, err := e.scope.Question(ctx, provider.ToolCall{ID: e.callID, Name: "ask_user", Arguments: args})
	if err != nil {
		return nil, err
	}
	var answer decisions.QuestionAnswer
	if err := json.Unmarshal([]byte(raw), &answer); err != nil {
		return nil, err
	}
	if answer.Skipped {
		return nil, nil
	}
	if answer.Text != "" {
		return &answer.Text, nil
	}
	if len(answer.Choices) == 1 {
		for i, opt := range spec.Options {
			if opt.ID == answer.Choices[0] {
				return &q.Choices[i].Value, nil
			}
		}
	}
	return nil, nil
}
