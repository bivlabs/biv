package core

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

type hostedSearch struct {
	offered bool
	fetch   bool
	limit   int
	used    int
	fixed   bool
}

func newHostedSearch(request Request, backend provider.Backend, reflection bool) *hostedSearch {
	searcher, hosts := backend.(provider.WebSearcher)
	if reflection || !hostedAllowed(request, "search_web") || request.Browser == nil || !request.Browser.Allows("search") || !hosts || !searcher.HostsWebSearch(request.Auth) {
		return &hostedSearch{}
	}
	_, fixed := backend.(provider.RunEnder)
	return &hostedSearch{offered: true, fetch: request.Research || request.Browser.Allows("fresh"),
		limit: request.Browser.MaxReads, fixed: fixed}
}

func (h *hostedSearch) input() *provider.WebSearch {
	if !h.offered || h.used >= h.limit {
		return nil
	}
	return &provider.WebSearch{Fetch: h.fetch, Limit: h.limit - h.used}
}

func (h *hostedSearch) tools(definitions []provider.Tool) []provider.Tool {
	if !h.offered {
		return definitions
	}
	return slices.DeleteFunc(slices.Clone(definitions), func(tool provider.Tool) bool { return tool.Name == "search_web" })
}

func (h *hostedSearch) record(calls []provider.HostedCall) bool {
	calls = slices.DeleteFunc(slices.Clone(calls), func(call provider.HostedCall) bool { return call.Call.Name == "image_generation" })
	h.used += len(calls)
	if !h.offered || h.fixed || !slices.ContainsFunc(calls, func(call provider.HostedCall) bool { return call.Failed }) {
		return false
	}
	h.offered = false
	return true
}

func (r runTools) recordHosted(ctx context.Context, executor tools.Executor, calls []provider.HostedCall) ([]provider.Message, bool, error) {
	if len(calls) == 0 {
		return nil, false, nil
	}
	j, err := r.activeJournal()
	if err != nil {
		return nil, false, err
	}
	asked := provider.Message{Role: provider.Assistant}
	for _, hosted := range calls {
		call := hosted.Call
		call.Hosted = true
		if !json.Valid(call.Arguments) {
			call.Arguments = json.RawMessage(`{}`)
		}
		asked.ToolCalls = append(asked.ToolCalls, call)
	}
	if err := j.append(Event{Kind: "message", Message: &asked}); err != nil {
		return nil, false, err
	}
	messages := []provider.Message{asked}
	image := false
	var imageError error
	for i, hosted := range calls {
		call := asked.ToolCalls[i]
		if err := j.append(Event{Kind: "tool_started", ToolCall: &call}); err != nil {
			return nil, image, err
		}
		if call.Name == "image_generation" {
			image = true
			hosted, err = r.persistHostedImage(ctx, executor, hosted)
			imageError = errors.Join(imageError, err)
		}
		result := provider.Message{Role: provider.ToolRole, ToolCallID: call.ID, Content: hosted.Result, IsError: hosted.Failed, ResultImages: hosted.ResultImages}
		if err := j.appendToolResult(call, &result); err != nil {
			return nil, image, errors.Join(imageError, err)
		}
		messages = append(messages, result)
	}
	return messages, image, imageError
}

func (h *hostedSearch) loopInput(j *journal) *provider.WebSearch {
	input := h.input()
	if input == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if !helperReadsLedger(j.run.Request) {
		return input
	}
	cap := remainingLookups(j)
	if cap <= 0 {
		return nil
	}
	input.Limit = min(input.Limit, cap)
	if h.fixed {
		input.Reserve = func(name string) error {
			j.mu.Lock()
			defer j.mu.Unlock()
			return reserveLookupLocked(j, provider.ToolCall{Name: name, Hosted: true})
		}
	}
	return input
}
