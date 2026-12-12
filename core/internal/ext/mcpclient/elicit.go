package mcpclient

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Choice struct{ Value, Label string }
type Question struct {
	Server, Message, Field, Title, Description string
	Choices                                    []Choice
}

type Elicitor interface {
	Elicit(context.Context, Question) (*string, error)
}

func (s *Session) elicit(ctx context.Context, r *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
	decline := &mcp.ElicitResult{Action: "decline"}
	q, ok := question(s.cfg.Name, r.Params)
	if !ok {
		if s.ports.Notice != nil {
			if err := s.ports.Notice(ctx, "unsupported_question"); err != nil {
				return nil, err
			}
		}
		return decline, nil
	}
	s.mu.Lock()
	active := s.active
	s.mu.Unlock()
	if active == nil || s.ports.Elicitor == nil {
		return decline, nil
	}
	ask, cancel := context.WithCancel(active)
	end := context.AfterFunc(ctx, cancel)
	defer func() { end(); cancel() }()
	select {
	case s.questions <- struct{}{}:
		defer func() { <-s.questions }()
	case <-ask.Done():
		return nil, ask.Err()
	}
	if err := ask.Err(); err != nil {
		return nil, err
	}
	answer, err := s.ports.Elicitor.Elicit(ask, q)
	if err != nil {
		return nil, err
	}
	if err = ask.Err(); err != nil {
		return nil, err
	}
	if answer == nil {
		return decline, nil
	}
	if len(q.Choices) > 0 && !slices.ContainsFunc(q.Choices, func(c Choice) bool { return c.Value == *answer }) {
		return decline, nil
	}
	return &mcp.ElicitResult{Action: "accept", Content: map[string]any{q.Field: *answer}}, nil
}

func question(server string, p *mcp.ElicitParams) (Question, bool) {
	var q Question
	if p.Mode != "" && p.Mode != "form" || p.URL != "" {
		return q, false
	}
	var schema struct {
		Type       string
		Properties map[string]struct {
			Type, Title, Description string
			Enum, EnumNames          []string
			OneOf                    []struct {
				Const *string
				Title string
			}
		}
	}
	data, err := json.Marshal(p.RequestedSchema)
	if err != nil || json.Unmarshal(data, &schema) != nil || schema.Type != "object" || len(schema.Properties) != 1 {
		return q, false
	}
	for key, f := range schema.Properties {
		if key == "" || f.Type != "string" {
			return q, false
		}
		q = Question{Server: server, Message: p.Message, Field: key, Title: f.Title, Description: f.Description}
		if f.Enum != nil && (len(f.Enum) == 0 || f.OneOf != nil) || f.OneOf != nil && len(f.OneOf) == 0 || f.EnumNames != nil && len(f.EnumNames) != len(f.Enum) {
			return q, false
		}
		for i, v := range f.Enum {
			label := v
			if f.EnumNames != nil {
				label = f.EnumNames[i]
			}
			q.Choices = append(q.Choices, Choice{v, label})
		}
		for _, o := range f.OneOf {
			if o.Const == nil {
				return q, false
			}
			q.Choices = append(q.Choices, Choice{*o.Const, o.Title})
		}
	}
	return q, true
}
