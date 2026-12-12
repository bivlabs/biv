package openai

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
)

func (s *responseStream) complete(r response) error {
	if r.Status != "completed" {
		return incomplete("response status " + r.Status)
	}
	if len(r.Error) > 0 && string(r.Error) != "null" {
		return ErrResponseFailed
	}
	for index, output := range r.Output {
		if item := s.matchOutput(index, output); !item.done {
			if err := s.accept(item, output, true); err != nil {
				return err
			}
		} else if item.item.Type == "function_call" || output.Type == "function_call" {
			if item.item.Type != output.Type || item.item.CallID != output.CallID || item.item.Name != output.Name {
				return protocolFailure("completed function identity changed")
			}
		}
	}
	indices := make([]int, 0, len(s.items))
	for index := range s.items {
		indices = append(indices, index)
	}
	slices.Sort(indices)
	seen := make(map[string]bool)
	var imageCount, imageBytes int
	var hostedItems []outputItem
	var citations []citation
	workPosition := -1
	for _, index := range indices {
		item := s.items[index]
		if !item.done {
			if kind := item.item.Type; kind == "" || kind == "message" || kind == "function_call" || kind == imageGenerationCall {
				return incomplete(fmt.Sprintf("output item %d (%s) never finished", index, kind))
			}
			continue
		}
		if !readItems[item.item.Type] {
			continue
		}
		if item.item.Type == imageGenerationCall {
			hostedItems = append(hostedItems, item.item)
			continue
		}
		if item.item.Type == "function_call" {
			if seen[item.item.CallID] {
				return protocolFailure("response repeats a tool call identifier")
			}
			seen[item.item.CallID] = true
			if s.work.Private(item.item.Name) {
				if workPosition < 0 {
					workPosition = 0
					if s.turn.Native != nil {
						workPosition = len(s.turn.Native.Blocks)
					}
				}
				continue
			}
		}
		if s.turn.Native == nil {
			s.turn.Native = &provider.NativeState{Provider: provider.OpenAI}
		}
		raw := item.item.Raw
		switch item.item.Type {
		case "function_call":
			call := provider.ToolCall{ID: item.item.CallID, Name: item.item.Name, Arguments: json.RawMessage(item.item.Arguments)}
			call = call.WithSafeArguments()
			if !jsonObject(call.Arguments) {
				return protocolFailure("function arguments are not an object")
			}
			if call.MalformedArguments != nil {
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(item.item.Raw, &fields); err != nil || fields["arguments"] == nil || string(fields["arguments"]) == "null" {
					return protocolFailure("function call has no argument string")
				}
				fields["arguments"] = json.RawMessage(`"{}"`)
				var err error
				raw, err = json.Marshal(fields)
				if err != nil {
					return err
				}
			}
			s.turn.ToolCalls = append(s.turn.ToolCalls, call)
		case "message":
			parts := make([]int, 0, len(item.parts))
			for part := range item.parts {
				parts = append(parts, part)
			}
			slices.Sort(parts)
			for _, part := range parts {
				s.turn.Text += item.parts[part]
			}
			citations = append(citations, cited(item)...)
		case webSearchCall:
			hostedItems = append(hostedItems, item.item)
		}
		s.turn.Native.Blocks = append(s.turn.Native.Blocks, raw)
	}
	for _, item := range hostedItems {
		var hosted provider.HostedCall
		var err error
		if seen[item.ID] {
			return protocolFailure("response repeats a hosted call identifier")
		}
		seen[item.ID] = true
		if item.Type == imageGenerationCall {
			hosted, err = generatedImage(item)
			imageCount++
			imageBytes += len(hosted.Image)
			if imageCount > images.MaxImages || imageBytes > images.MaxTotalBytes {
				return protocolFailure("generated images exceed the selection limits")
			}
		} else {
			hosted, err = hostedSearch(item, citations)
		}
		if err != nil {
			return err
		}
		s.turn.Hosted = append(s.turn.Hosted, hosted)
	}
	if r.Usage != nil {
		usage, err := r.Usage.normalized()
		if err != nil {
			return err
		}
		s.turn.Usage = usage
	}
	recovered, err := s.candidates.Finish(&s.turn, s.emit)
	if recovered && s.turn.Native != nil {
		raw, err := json.Marshal(inputItem{Type: "message", Role: "assistant", Content: []content{{Type: "output_text", Text: s.turn.Text}}})
		if err != nil {
			return err
		}
		s.turn.Native.Blocks = slices.Insert(s.turn.Native.Blocks, workPosition, json.RawMessage(raw))
	}
	return err
}

func (s *responseStream) matchOutput(index int, output outputItem) *outputState {
	var found *outputState
	if output.ID != "" {
		for _, item := range s.items {
			if item.item.ID == output.ID {
				found = item
			}
		}
	} else {
		found = s.items[index]
	}
	if found != nil {
		return found
	}
	slot := index
	for s.items[slot] != nil {
		slot++
	}
	found = &outputState{parts: make(map[int]string)}
	s.items[slot] = found
	return found
}
