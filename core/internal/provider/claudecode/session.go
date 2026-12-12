package claudecode

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
)

type sessionState struct {
	Type       string `json:"type"`
	SessionID  string `json:"session_id"`
	NoPictures bool   `json:"no_pictures,omitempty"`
}

var _ provider.PictureHolder = (*Client)(nil)

func (c *Client) Unseen(messages []provider.Message) []provider.Message {
	_, known := keptSession(messages)
	return messages[known+1:]
}

func (c *Client) HoldsPictures(input provider.Input) bool {
	c.mu.Lock()
	r := c.runs[input.RunID]
	c.mu.Unlock()
	return r != nil && r.pictures
}

func keptSession(messages []provider.Message) (session sessionState, known int) {
	known = -1
	for i, message := range messages {
		if message.Native == nil || message.Native.Provider != provider.Anthropic {
			continue
		}
		for _, block := range message.Native.Blocks {
			var state sessionState
			if json.Unmarshal(block, &state) == nil && state.Type == "claude_code_session" && state.SessionID != "" {
				session, known = state, i
			}
		}
	}
	if known >= 0 && !session.NoPictures && picturesWithheld(messages[:known+1]) {
		return sessionState{}, -1
	}
	return session, known
}

func picturesWithheld(messages []provider.Message) bool {
	return slices.ContainsFunc(messages, func(m provider.Message) bool { return m.PicturesWithheld > 0 })
}

func conversation(messages []provider.Message) (session sessionState, text string, attach []images.Ref) {
	session, known := keptSession(messages)
	rest, request := messages[known+1:], provider.Message{}
	if n := len(rest); n > 0 && rest[n-1].Role == provider.User {
		request, rest = rest[n-1], rest[:n-1]
	}
	var budget imageBudget
	own := budget.take(request.Images)
	earlier := make([][]images.Ref, len(rest))
	for i := len(rest) - 1; i >= 0; i-- {
		earlier[i] = budget.take(rest[i].Images)
	}
	if len(rest) == 0 {
		return session, request.Content + imageNote(0, len(request.Images)-len(own)), own
	}
	var b strings.Builder
	b.WriteString("Earlier in this conversation, outside this session:\n")
	for i, message := range rest {
		label := "[" + string(message.Role) + "] "
		if message.Role == provider.ToolRole {
			label = "[tool result] "
			if message.IsError {
				label = "[tool error] "
			}
		}
		if message.Content != "" {
			b.WriteString(label + message.Content + "\n")
		}
		if n := len(earlier[i]); n > 0 {
			fmt.Fprintf(&b, "%s%d image(s) attached\n", label, n)
			attach = append(attach, earlier[i]...)
		}
		if n := len(message.Images) - len(earlier[i]); n > 0 {
			fmt.Fprintf(&b, "%s%d image(s) not shown\n", label, n)
		}
		for _, call := range message.ToolCalls {
			fmt.Fprintf(&b, "[assistant called %s with %s]\n", call.Name, call.Arguments)
		}
	}
	b.WriteString("\nCurrent request:\n" + request.Content + imageNote(0, len(request.Images)-len(own)))
	return session, b.String(), append(attach, own...)
}
