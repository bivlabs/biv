package anthropic

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/provider"
)

type streamBlock struct {
	content contentBlock
	kind    string
	closed  bool
	call    provider.ToolCall
	json    strings.Builder
}

type messageStream struct {
	work         provider.WorkWire
	candidates   provider.WorkCandidates
	workPosition int
	wireCalls    int
	turn         provider.Turn
	emit         func(string) error
	progress     func(provider.Progress) error
	blocks       []*streamBlock
	started      bool
	finished     bool
	cut          bool
	stopReason   string
}

func (s *messageStream) receive(name string, data []byte) error {
	var event streamEvent
	if json.Unmarshal(data, &event) != nil || event.Type == "" ||
		(name != "" && name != event.Type) {
		return errProtocol
	}
	if event.Type == "error" {
		switch event.Error.Type {
		case "authentication_error", "permission_error":
			return provider.ErrAuthentication
		default:
			return errStream
		}
	}
	switch event.Type {
	case "message_start":
		if s.started || event.Message == nil {
			return errProtocol
		}
		s.started = true
		usage, err := event.Message.Usage.merge(s.turn.Usage)
		if err != nil {
			return errProtocol
		}
		s.turn.Usage = usage
	case "content_block_start":
		if !s.started || s.stopReason != "" || event.Index == nil ||
			*event.Index != len(s.blocks) || event.ContentBlock == nil {
			return errProtocol
		}
		for _, block := range s.blocks {
			if !block.closed {
				return errProtocol
			}
		}
		content := event.ContentBlock
		block := &streamBlock{kind: content.Type, content: *content}
		switch content.Type {
		case "text":
			if content.Text == nil {
				return errProtocol
			}
			if err := s.text(*content.Text); err != nil {
				return err
			}
		case "tool_use":
			if content.ID == "" || content.Name == "" {
				return errProtocol
			}
			for _, previous := range s.blocks {
				if previous.kind == "tool_use" && previous.content.ID == content.ID {
					return errProtocol
				}
			}
			s.wireCalls++
			if s.work.Private(content.Name) {
				if !s.work.Offered {
					block.content.Input = nil
				}
				if len(block.content.Input) > s.candidates.Budget() {
					s.candidates.Overflow()
					block.content.Input = nil
				}
				break
			}
			if !jsonObject(content.Input) {
				return errProtocol
			}
			block.call = provider.ToolCall{ID: content.ID, Name: content.Name, Arguments: content.Input}
			if err := s.report(provider.Progress{Kind: provider.ProgressToolCall, CallID: content.ID, Name: content.Name}); err != nil {
				return err
			}
		case "thinking":
		case "redacted_thinking":
			if content.Data == "" {
				return errProtocol
			}
		default:
			return errProtocol
		}
		s.blocks = append(s.blocks, block)
	case "content_block_delta":
		block, err := s.openBlock(event.Index)
		if err != nil || event.Delta == nil {
			return errProtocol
		}
		switch event.Delta.Type {
		case "text_delta":
			if block.kind != "text" || event.Delta.Text == nil {
				return errProtocol
			}
			text := *block.content.Text + *event.Delta.Text
			block.content.Text = &text
			return s.text(*event.Delta.Text)
		case "input_json_delta":
			if block.kind != "tool_use" || event.Delta.PartialJSON == nil {
				return errProtocol
			}
			if s.work.Private(block.content.Name) {
				if s.work.Offered {
					delta := *event.Delta.PartialJSON
					if len(delta) > s.candidates.Budget()-block.json.Len() {
						s.candidates.Overflow()
						block.json.Reset()
						block.content.Input = nil
					} else {
						block.json.WriteString(delta)
					}
				}
				return nil
			}
			block.json.WriteString(*event.Delta.PartialJSON)
			return s.report(provider.Progress{Kind: provider.ProgressToolCall, CallID: block.call.ID, Text: *event.Delta.PartialJSON})
		case "thinking_delta":
			if block.kind != "thinking" || event.Delta.Thinking == nil {
				return errProtocol
			}
			block.content.Thinking += *event.Delta.Thinking
			return s.report(provider.Progress{Kind: provider.ProgressThinking, Text: *event.Delta.Thinking})
		case "signature_delta":
			if block.kind != "thinking" || event.Delta.Signature == nil {
				return errProtocol
			}
			block.content.Signature += *event.Delta.Signature
		default:
			return errProtocol
		}
	case "content_block_stop":
		block, err := s.openBlock(event.Index)
		if err != nil {
			return err
		}
		if block.kind == "tool_use" {
			if s.work.Private(block.content.Name) {
				if s.work.Offered {
					raw := block.content.Input
					if block.json.Len() > 0 {
						raw = []byte(block.json.String())
					}
					s.candidates.Add(raw)
					if s.workPosition < 0 {
						s.workPosition = 0
						if s.turn.Native != nil {
							s.workPosition = len(s.turn.Native.Blocks)
						}
					}
				}
				block.content.Input = nil
				block.json.Reset()
				block.closed = true
				return nil
			}
			if block.json.Len() > 0 {
				block.call.Arguments = json.RawMessage(block.json.String())
			}
			block.call = block.call.WithSafeArguments()
			if !jsonObject(block.call.Arguments) {
				s.cut, block.closed = true, true
				return nil
			}
			s.turn.ToolCalls = append(s.turn.ToolCalls, block.call)
			block.content.Input = block.call.Arguments
			if err := s.report(provider.Progress{Kind: provider.ProgressToolCallDone, CallID: block.call.ID}); err != nil {
				return err
			}
		}
		if block.kind == "thinking" && block.content.Signature == "" {
			s.cut, block.closed = true, true
			return nil
		}
		raw, err := json.Marshal(block.content)
		if err != nil {
			return errProtocol
		}
		if s.turn.Native == nil {
			s.turn.Native = &provider.NativeState{Provider: provider.Anthropic}
		}
		s.turn.Native.Blocks = append(s.turn.Native.Blocks, raw)
		block.closed = true
	case "message_delta":
		if !s.started || event.Delta == nil {
			return errProtocol
		}
		for _, block := range s.blocks {
			if !block.closed {
				return errProtocol
			}
		}
		if event.Delta.StopReason != nil {
			s.stopReason = *event.Delta.StopReason
		}
		usage, err := event.Usage.merge(s.turn.Usage)
		if err != nil {
			return errProtocol
		}
		s.turn.Usage = usage
	case "message_stop":
		if !s.started || s.stopReason == "" {
			return provider.ErrIncompleteStream
		}
		for _, block := range s.blocks {
			if !block.closed {
				return provider.ErrIncompleteStream
			}
		}
		switch s.stopReason {
		case "end_turn", "stop_sequence":
			if s.cut || s.wireCalls != 0 {
				return errProtocol
			}
		case "tool_use":
			if s.cut || s.wireCalls == 0 {
				return errProtocol
			}
		case "max_tokens":
			return provider.ErrOutputLimit
		case "pause_turn", "model_context_window_exceeded":
			return provider.ErrIncompleteStream
		default:
			return errStream
		}
		recovered, err := s.candidates.Finish(&s.turn, s.emit)
		if err != nil {
			return err
		}
		if recovered && s.turn.Native != nil {
			raw, err := json.Marshal(contentBlock{Type: "text", Text: &s.turn.Text})
			if err != nil {
				return err
			}
			s.turn.Native.Blocks = slices.Insert(s.turn.Native.Blocks, s.workPosition, json.RawMessage(raw))
		}
		s.finished = true
		return errDone
	default:
	}
	return nil
}

func (s *messageStream) openBlock(index *int) (*streamBlock, error) {
	if !s.started || s.stopReason != "" || index == nil ||
		*index < 0 || *index >= len(s.blocks) || s.blocks[*index].closed {
		return nil, errProtocol
	}
	return s.blocks[*index], nil
}

func (s *messageStream) report(progress provider.Progress) error {
	if s.progress == nil {
		return nil
	}
	return s.progress(progress)
}

func (s *messageStream) text(text string) error {
	s.turn.Text += text
	if text != "" && s.emit != nil {
		return s.emit(text)
	}
	return nil
}
