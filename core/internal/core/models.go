package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/bivlabs/biv/core/internal/provider"
)

type ModelQuery struct {
	Provider provider.Name     `json:"provider"`
	Auth     provider.AuthMode `json:"auth"`
	Model    string            `json:"model"`
}

func (e *Engine) DescribeModel(ctx context.Context, query ModelQuery) (provider.ModelInfo, error) {
	return e.describeModel(ctx, query, Request{Provider: query.Provider, Auth: query.Auth}, nil, true)
}

func (e *Engine) describeModel(ctx context.Context, query ModelQuery, request Request, j *journal, backoff bool) (provider.ModelInfo, error) {
	if (query.Provider != provider.OpenAI && query.Provider != provider.Anthropic) ||
		(query.Auth != provider.APIKey && query.Auth != provider.OAuth) ||
		strings.TrimSpace(query.Model) == "" || len(query.Model) > 256 {
		return provider.ModelInfo{}, ErrInvalid
	}
	backend, err := e.routes.Backend(ctx, query.Provider, query.Auth)
	if err != nil {
		return provider.ModelInfo{}, err
	}
	inspector, ok := backend.(provider.ModelInspector)
	if named, byName := backend.(provider.NameDescriber); !ok && byName {
		info := named.DescribeName(query.Model)
		info.Provider, info.Auth = query.Provider, query.Auth
		return info, nil
	}
	if !ok {
		return provider.ModelInfo{}, fmt.Errorf("%w: model inspection is unavailable", ErrInvalid)
	}
	request, release, err := e.acquireAuth(ctx, request)
	if err != nil {
		return provider.ModelInfo{}, err
	}
	if release != nil {
		defer release()
	}
	credential, err := e.credentialsForRequest(ctx, request)
	if err != nil {
		return provider.ModelInfo{}, err
	}
	call, releaseSlot, err := e.admitModel(ctx, j, request, "model_inspection")
	if err != nil {
		return provider.ModelInfo{}, err
	}
	info, err := inspector.DescribeModel(ctx, query.Model, credential)
	if backoff {
		e.modelBackoff(call, err)
	}
	releaseSlot()
	if err == nil {
		e.windows.remember(query, info, e.now())
	}
	return info, err
}

func (e *Engine) modelLimits(ctx context.Context, j *journal, request Request) (Request, ModelWindow, error) {
	backend, err := e.routes.Backend(ctx, request.Provider, request.Auth)
	if err != nil {
		return Request{}, ModelWindow{}, err
	}
	if !request.ModelLimits && request.MaxTokens != 0 {
		return request, e.runWindow(ctx, j, request, backend), nil
	}
	if _, inspects := backend.(provider.ModelInspector); !inspects && !request.ModelLimits {
		return request, e.runWindow(ctx, j, request, backend), nil
	}
	info, err := e.describeModel(ctx, ModelQuery{request.Provider, request.Auth, request.Model}, request, j, true)
	if err != nil {
		return Request{}, ModelWindow{}, err
	}
	if err := j.append(Event{Kind: "model_info", ModelInfo: &info}); err != nil {
		return Request{}, ModelWindow{}, err
	}
	var window ModelWindow
	switch {
	case request.ContextWindowTokens > 0:
		window = ModelWindow{Tokens: request.ContextWindowTokens, Source: "request"}
	case info.ContextWindowTokens != nil:
		window = knownWindow(*info.ContextWindowTokens, "model_info")
	}
	if request.ModelLimits && info.Lifecycle == "retired" {
		return Request{}, ModelWindow{}, fmt.Errorf("%w: selected model is retired", ErrInvalid)
	}
	if request.MaxTokens == 0 {
		switch {
		case info.MaxOutputTokens != nil:
			request.MaxTokens = int(*info.MaxOutputTokens)
		case request.Provider == provider.Anthropic:
			return Request{}, ModelWindow{}, fmt.Errorf("%w: model output maximum is unknown; specify max_tokens explicitly", ErrInvalid)
		}
	}
	if !request.ModelLimits {
		parsed, err := reparseRun(request)
		return parsed, window, err
	}
	if info.MaxOutputTokens != nil && int64(request.MaxTokens) > *info.MaxOutputTokens {
		return Request{}, ModelWindow{}, fmt.Errorf("%w: output limit exceeds model metadata", ErrInvalid)
	}
	ceiling := info.MaxContextWindowTokens
	if ceiling == nil {
		ceiling = info.ContextWindowTokens
	}
	if request.ContextWindowTokens == 0 {
		if info.ContextWindowTokens == nil {
			return Request{}, ModelWindow{}, fmt.Errorf("%w: model capacity is unknown; specify --context-window-tokens explicitly", ErrInvalid)
		}
		request.ContextWindowTokens = *info.ContextWindowTokens
	} else if ceiling != nil && request.ContextWindowTokens > *ceiling {
		return Request{}, ModelWindow{}, fmt.Errorf("%w: context window exceeds model metadata", ErrInvalid)
	}
	if info.EffectiveInputPercent != nil {
		percentage := *info.EffectiveInputPercent
		headroom := request.ContextWindowTokens - request.ContextWindowTokens*percentage/100
		request.ContextMarginTokens = max(request.ContextMarginTokens, headroom-int64(request.MaxTokens))
	}
	parsed, err := reparseRun(request)
	return parsed, window, err
}

func reparseRun(request Request) (Request, error) {
	origin := request.Reminder
	request.Reminder = nil
	parsed, err := ParseRequest(request)
	if err != nil {
		return Request{}, err
	}
	parsed.Reminder = origin
	return parsed, nil
}
