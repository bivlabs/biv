package openai

import (
	"encoding/json"
	"fmt"

	"github.com/bivlabs/biv/core/internal/provider"
)

type outputItem struct {
	Raw           json.RawMessage `json:"-"`
	ID            string          `json:"id"`
	Type          string          `json:"type"`
	Status        string          `json:"status"`
	CallID        string          `json:"call_id"`
	Name          string          `json:"name"`
	Arguments     string          `json:"arguments"`
	Content       []outputContent `json:"content"`
	Action        json.RawMessage `json:"action"`
	Result        string          `json:"result"`
	RevisedPrompt string          `json:"revised_prompt"`
}

func (item *outputItem) UnmarshalJSON(data []byte) error {
	type wireItem outputItem
	var parsed wireItem
	if err := json.Unmarshal(data, &parsed); err != nil {
		return err
	}
	*item = outputItem(parsed)
	if item.Type != imageGenerationCall {
		item.Raw = append(json.RawMessage(nil), data...)
	}
	return nil
}

type outputContent struct {
	Type        string       `json:"type"`
	Text        string       `json:"text"`
	Refusal     string       `json:"refusal"`
	Annotations []annotation `json:"annotations"`
}

type annotation struct {
	Type  string `json:"type"`
	URL   string `json:"url"`
	Title string `json:"title"`
	Start int    `json:"start_index"`
	End   int    `json:"end_index"`
}

type responseUsage struct {
	Input  *int64 `json:"input_tokens"`
	Output *int64 `json:"output_tokens"`
	Detail struct {
		Cached *int64 `json:"cached_tokens"`
		Write  *int64 `json:"cache_write_tokens"`
	} `json:"input_tokens_details"`
}

func (u responseUsage) normalized() (provider.Usage, error) {
	if u.Input == nil || u.Output == nil {
		return provider.Usage{}, protocolFailure("response usage counters are invalid")
	}
	usage, err := provider.ParseUsage(provider.OpenAI, u.Input, u.Output, u.Detail.Cached, u.Detail.Write)
	if err != nil {
		return provider.Usage{}, protocolFailure("response usage counters are invalid")
	}
	return usage, nil
}

type response struct {
	Status string          `json:"status"`
	Output []outputItem    `json:"output"`
	Usage  *responseUsage  `json:"usage"`
	Error  json.RawMessage `json:"error"`
}

type streamEvent struct {
	Type         string      `json:"type"`
	Index        *int        `json:"output_index"`
	ContentIndex *int        `json:"content_index"`
	ItemID       string      `json:"item_id"`
	Delta        string      `json:"delta"`
	Text         string      `json:"text"`
	Refusal      string      `json:"refusal"`
	Arguments    string      `json:"arguments"`
	Item         *outputItem `json:"item"`
	Response     *response   `json:"response"`
	Code         string      `json:"code"`
}

func failureCode(e streamEvent) string {
	if e.Code != "" {
		return e.Code
	}
	var body struct {
		Code string `json:"code"`
	}
	if e.Response != nil && json.Unmarshal(e.Response.Error, &body) == nil {
		return body.Code
	}
	return ""
}

type responseStream struct {
	work       provider.WorkWire
	candidates provider.WorkCandidates
	items      map[int]*outputState
	emit       func(string) error
	progress   func(provider.Progress) error
	thought    bool
	turn       provider.Turn
	compacting bool
	images     bool
}

func (s *responseStream) receive(event string, data []byte) error {
	if string(data) == "[DONE]" {
		return incomplete("[DONE] arrived before response.completed")
	}
	var e streamEvent
	if json.Unmarshal(data, &e) != nil || e.Type == "" || event != "" && event != e.Type {
		return protocolFailure("malformed or mismatched event envelope")
	}
	switch e.Type {
	case "error", "response.failed":
		if failureCode(e) == "context_length_exceeded" {
			return fmt.Errorf("%w: %w", provider.ErrContextOverflow, ErrResponseFailed)
		}
		return ErrResponseFailed
	case "response.incomplete", "response.cancelled":
		return incomplete(e.Type)
	case "response.completed":
		if e.Response == nil {
			return protocolFailure("completion has no response")
		}
		if err := s.complete(*e.Response); err != nil {
			return err
		}
		return errCompleted
	case "response.reasoning_summary_part.added":
		if s.thought {
			return s.report(provider.Progress{Kind: provider.ProgressThinking, Text: "\n\n"})
		}
		return nil
	case "response.reasoning_summary_text.delta":
		if e.Delta == "" {
			return nil
		}
		s.thought = true
		return s.report(provider.Progress{Kind: provider.ProgressThinking, Text: e.Delta})
	case "response.output_item.added", "response.output_item.done",
		"response.output_text.delta", "response.output_text.done",
		"response.refusal.delta", "response.refusal.done",
		"response.function_call_arguments.delta", "response.function_call_arguments.done":
		if e.Index == nil || *e.Index < 0 {
			return protocolFailure("output event lacks a valid index")
		}
	default:
		return nil
	}
	item := s.items[*e.Index]
	if item == nil {
		item = &outputState{parts: make(map[int]string)}
		s.items[*e.Index] = item
	}
	if e.ItemID != "" {
		if item.item.ID != "" && item.item.ID != e.ItemID {
			return protocolFailure("stream item identifier changed")
		}
		item.item.ID = e.ItemID
	}
	switch e.Type {
	case "response.output_item.added", "response.output_item.done":
		if e.Item == nil {
			return protocolFailure("output event has no item")
		}
		return s.accept(item, *e.Item, e.Type == "response.output_item.done")
	case "response.output_text.delta", "response.refusal.delta":
		if e.ContentIndex == nil || *e.ContentIndex < 0 || item.done {
			return protocolFailure("text delta metadata is invalid")
		}
		return s.text(item, *e.ContentIndex, item.parts[*e.ContentIndex]+e.Delta)
	case "response.output_text.done", "response.refusal.done":
		if e.ContentIndex == nil || *e.ContentIndex < 0 {
			return protocolFailure("text completion has no content index")
		}
		text := e.Text
		if e.Type == "response.refusal.done" {
			text = e.Refusal
		}
		return s.text(item, *e.ContentIndex, text)
	case "response.function_call_arguments.delta":
		if item.done || item.argumentsDone {
			return protocolFailure("function delta arrived after completion")
		}
		item.appendArguments(e.Delta)
		item.deltaBytes = item.argumentBytes
		if item.started && item.item.Type == "function_call" && item.previewed == item.argumentBytes-len(e.Delta) && e.Delta != "" {
			item.previewed = item.argumentBytes
			return s.report(provider.Progress{Kind: provider.ProgressToolCall, CallID: item.item.CallID, Text: e.Delta})
		}
	case "response.function_call_arguments.done":
		if !item.matchesArguments(e.Arguments) {
			return protocolFailure("function arguments completion is inconsistent")
		}
		item.appendArguments(e.Arguments[item.argumentBytes:])
		item.argumentsDone = true
	}
	return nil
}

func incomplete(reason string) error {
	return fmt.Errorf("%w: %s", provider.ErrIncompleteStream, reason)
}
