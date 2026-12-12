package openai

import (
	"bytes"
	"crypto/sha256"
	"hash"
	"strings"

	"github.com/bivlabs/biv/core/internal/provider"
)

var readItems = map[string]bool{"message": true, "function_call": true, "reasoning": true,
	"compaction": true, "compaction_summary": true, webSearchCall: true, imageGenerationCall: true}

type outputState struct {
	item          outputItem
	parts         map[int]string
	digest        hash.Hash
	argumentBytes int
	previewed     int
	deltaBytes    int
	argumentsDone bool
	done          bool
	reported      bool
	started       bool
}

func (s *outputState) appendArguments(delta string) {
	if delta == "" {
		return
	}
	if s.digest == nil {
		s.digest = sha256.New()
	}
	s.digest.Write([]byte(delta))
	s.argumentBytes += len(delta)
}

func (s *outputState) matchesArguments(final string) bool {
	if len(final) < s.argumentBytes || s.argumentsDone && len(final) != s.argumentBytes {
		return false
	}
	if s.digest == nil {
		return true
	}
	sum := sha256.Sum256([]byte(final[:s.argumentBytes]))
	return bytes.Equal(sum[:], s.digest.Sum(nil))
}

func (s *responseStream) accept(state *outputState, item outputItem, done bool) error {
	old := state.item
	if item.Type == "" || old.Type != "" && old.Type != item.Type ||
		old.ID != "" && old.ID != item.ID ||
		old.CallID != "" && old.CallID != item.CallID ||
		old.Name != "" && old.Name != item.Name {
		return protocolFailure("output item identity changed")
	}
	if done && item.Status != "" && item.Status != "completed" && item.Type != webSearchCall && item.Type != imageGenerationCall {
		return incomplete(item.Type + " finished " + item.Status)
	}
	if state.done && !done {
		return protocolFailure("completed output item reopened")
	}
	switch item.Type {
	case "function_call":
		if len(state.parts) != 0 {
			return protocolFailure("function call contains text parts")
		}
		if !done {
			item.Raw, item.Arguments = nil, ""
		}
		private := s.work.Private(item.Name)
		if done {
			if item.CallID == "" || item.Name == "" || !state.matchesArguments(item.Arguments) {
				return protocolFailure("function call finalization is inconsistent")
			}
			state.appendArguments(item.Arguments[state.argumentBytes:])
			state.argumentsDone = true
		}
		if private {
			if done && !state.done && s.work.Offered {
				if len(item.Arguments) > s.candidates.Budget() {
					s.candidates.Overflow()
				} else {
					s.candidates.Add([]byte(item.Arguments))
				}
			}
			item.Raw, item.Arguments = nil, ""
			break
		}
		if !state.started && item.Name != "" && item.CallID != "" {
			state.started = true
			if err := s.report(provider.Progress{Kind: provider.ProgressToolCall, CallID: item.CallID, Name: item.Name}); err != nil {
				return err
			}
		}
		if done && !state.reported {
			if state.previewed < state.deltaBytes {
				if err := s.report(provider.Progress{Kind: provider.ProgressToolCall, CallID: item.CallID, Text: item.Arguments[state.previewed:state.deltaBytes]}); err != nil {
					return err
				}
			}
			state.reported = true
			if err := s.report(provider.Progress{Kind: provider.ProgressToolCallDone, CallID: item.CallID}); err != nil {
				return err
			}
		}
	case "message":
		if state.argumentBytes != 0 {
			return protocolFailure("message contains function arguments")
		}
		if done {
			for index := range state.parts {
				if index >= len(item.Content) {
					return incomplete("message finished without a streamed content part")
				}
			}
			for index, part := range item.Content {
				var text string
				switch part.Type {
				case "output_text":
					text = part.Text
				case "refusal":
					text = part.Refusal
				default:
					return protocolFailure("unsupported message content type")
				}
				if err := s.text(state, index, text); err != nil {
					return err
				}
			}
		}
	case webSearchCall:
		if len(state.parts) != 0 || state.argumentBytes != 0 {
			return protocolFailure("web search call contains text or arguments")
		}
		if err := s.reportSearch(state, item, done); err != nil {
			return err
		}
	case imageGenerationCall:
		if !s.images || len(state.parts) != 0 || state.argumentBytes != 0 {
			return protocolFailure("unoffered or malformed image generation call")
		}
		if state.done && (old.Result != item.Result || old.Status != item.Status || old.RevisedPrompt != item.RevisedPrompt) {
			return protocolFailure("completed image generation changed")
		}
		if err := s.reportImage(state, item, done); err != nil {
			return err
		}
	case "reasoning":
		if len(state.parts) != 0 || state.argumentBytes != 0 {
			return protocolFailure("reasoning item contains incompatible deltas")
		}
	case "compaction", "compaction_summary":
		if !s.compacting || len(state.parts) != 0 || state.argumentBytes != 0 {
			return protocolFailure("unexpected compaction output")
		}
	default:
	}
	state.item, state.done = item, done
	return nil
}

func (s *responseStream) reportSearch(state *outputState, item outputItem, done bool) error {
	if !state.started && item.ID != "" {
		state.started = true
		if err := s.report(provider.Progress{Kind: provider.ProgressToolCall, CallID: item.ID, Name: webSearch}); err != nil {
			return err
		}
	}
	if !done || state.reported || !state.started {
		return nil
	}
	state.reported = true
	if err := s.report(provider.Progress{Kind: provider.ProgressToolCall, CallID: item.ID, Text: string(searchArguments(item))}); err != nil {
		return err
	}
	return s.report(provider.Progress{Kind: provider.ProgressToolCallDone, CallID: item.ID})
}

func (s *responseStream) report(progress provider.Progress) error {
	if s.progress == nil {
		return nil
	}
	return s.progress(progress)
}

func (s *responseStream) text(state *outputState, index int, text string) error {
	previous := state.parts[index]
	if !strings.HasPrefix(text, previous) || state.done && text != previous {
		return protocolFailure("text snapshot does not extend prior deltas")
	}
	delta := strings.TrimPrefix(text, previous)
	if delta != "" && s.emit != nil {
		if err := s.emit(delta); err != nil {
			return err
		}
	}
	state.parts[index] = text
	return nil
}
