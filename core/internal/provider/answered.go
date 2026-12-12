package provider

import "fmt"

func (input Input) AnsweredResults(messages []Message) []Message {
	open := map[string]int{}
	var rewritten []Message
	for i, message := range messages {
		switch {
		case message.Role == Assistant:
			for _, call := range message.ToolCalls {
				open[call.ID]++
			}
		case message.Role == ToolRole && open[message.ToolCallID] > 0:
			open[message.ToolCallID]--
		case message.Role == ToolRole && message.ToolCallID != "" && len(message.ToolCalls) == 0:
			if rewritten == nil {
				rewritten = append(make([]Message, 0, len(messages)), messages[:i]...)
			}
			rewritten = append(rewritten, input.unansweredResult(message))
			continue
		}
		if rewritten != nil {
			rewritten = append(rewritten, message)
		}
	}
	if rewritten == nil {
		return messages
	}
	return rewritten
}

func (input Input) unansweredResult(result Message) Message {
	label := "[engine result " + result.ToolCallID
	if result.IsError {
		label += ", failed"
	}
	text := Message{Role: User, Content: label + "]\n" + result.Content}
	for _, ref := range result.ResultImages {
		if _, ok := input.ImageData[ref.ID]; ok {
			text.Images = append(text.Images, ref)
		}
	}
	if dropped := len(result.ResultImages) - len(text.Images); dropped > 0 {
		text.Content += fmt.Sprintf("\n(%d earlier screenshot(s) no longer attached)", dropped)
	}
	return text
}
