package provider

import "slices"

func HostedAsText(messages []Message, native Name) []Message {
	calls := map[string]ToolCall{}
	for _, message := range messages {
		if message.Role == Assistant {
			for _, call := range message.ToolCalls {
				if call.Hosted {
					calls[call.ID] = call
				}
			}
		}
	}
	if len(calls) == 0 {
		return messages
	}
	rewritten := make([]Message, 0, len(messages))
	for i, message := range messages {
		switch {
		case message.Role == Assistant && slices.ContainsFunc(message.ToolCalls, func(call ToolCall) bool { return call.Hosted }):
			message.ToolCalls = slices.DeleteFunc(slices.Clone(message.ToolCalls), func(call ToolCall) bool { return call.Hosted })
			if len(message.ToolCalls) == 0 {
				message.ToolCalls = nil
				if message.Content == "" && message.Native == nil && len(message.Images) == 0 {
					continue
				}
			}
		case message.Role == ToolRole && calls[message.ToolCallID].Hosted:
			if calls[message.ToolCallID].Name == "image_generation" {
				break
			}
			if native != "" && replays(messages[i+1:], native) {
				continue
			}
			message = Message{Role: Assistant, Content: HostedText(calls[message.ToolCallID], message)}
		case message.Role == Assistant && message.Content == "" && message.Native == nil &&
			len(message.ToolCalls) == 0 && len(message.Images) == 0 && len(message.ResultImages) == 0:
			continue
		}
		rewritten = append(rewritten, message)
	}
	return rewritten
}

func replays(messages []Message, native Name) bool {
	for _, message := range messages {
		if message.Role != Assistant {
			continue
		}
		if message.Content == "" && message.Native == nil &&
			!slices.ContainsFunc(message.ToolCalls, func(call ToolCall) bool { return !call.Hosted }) {
			continue
		}
		return message.Native != nil && message.Native.Provider == native
	}
	return false
}

func HostedText(call ToolCall, result Message) string {
	label := "[hosted " + call.Name + " " + string(call.Arguments)
	if result.IsError {
		label += ", failed"
	}
	return label + "]\n" + result.Content
}
