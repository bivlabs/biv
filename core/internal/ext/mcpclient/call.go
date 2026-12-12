package mcpclient

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Result struct {
	Text              string
	StructuredContent any
	IsError           bool
	Meta              json.RawMessage
}

func (s *Session) CallOffered(ctx context.Context, name string, schema, args json.RawMessage) (Result, error) {
	if s.cfg.Transport == "http" {
		tool := &mcp.Tool{Name: name, InputSchema: schema}
		result, err := s.sdk.ListTools(context.WithValue(ctx, pinnedDefinition{}, tool), &mcp.ListToolsParams{})
		if err != nil {
			return Result{}, err
		}
		if len(result.Tools) != 1 || result.Tools[0].Name != name {
			return Result{}, fmt.Errorf("invalid pinned definition for %s", name)
		}
	}
	return s.Call(ctx, name, args)
}

func (s *Session) Call(ctx context.Context, tool string, args json.RawMessage) (Result, error) {
	select {
	case s.calls <- struct{}{}:
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	defer func() { <-s.calls }()
	select {
	case s.questions <- struct{}{}:
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	ctx, stop := context.WithCancel(ctx)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		<-s.questions
		stop()
		return Result{}, mcp.ErrConnectionClosed
	}
	s.active, s.stop = ctx, stop
	s.mu.Unlock()
	<-s.questions
	defer func() { s.mu.Lock(); stop(); s.active, s.stop = nil, nil; s.mu.Unlock() }()
	p := &mcp.CallToolParams{Name: tool}
	if len(args) > 0 {
		p.Arguments = args
	}
	r, err := s.sdk.CallTool(ctx, p)
	if err != nil {
		return Result{}, err
	}
	var text []string
	for _, c := range r.Content {
		var line string
		switch c := c.(type) {
		case *mcp.TextContent:
			line = c.Text
		case *mcp.ImageContent:
			line = "[image: " + c.MIMEType + "]"
		case *mcp.AudioContent:
			line = "[audio: " + c.MIMEType + "]"
		case *mcp.ResourceLink:
			line = "[resource link: " + c.URI + "]"
		case *mcp.EmbeddedResource:
			line = "[embedded resource]"
		default:
			line = "[non-text content]"
		}
		text = append(text, line)
	}
	out := Result{Text: strings.Join(text, "\n"), StructuredContent: r.StructuredContent, IsError: r.IsError}
	if len(r.Meta) > 0 {
		if out.Meta, err = json.Marshal(r.Meta); err != nil {
			return Result{}, err
		}
	}
	return out, nil
}
