package core

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

const (
	windowFreshFor      = 24 * time.Hour
	windowLookupTimeout = 5 * time.Second
	windowLookupBackoff = 5 * time.Minute
)

type ModelWindow struct {
	Tokens int64  `json:"tokens"`
	Source string `json:"source"`
}

type modelWindows struct {
	mu      sync.Mutex
	entries map[ModelQuery]*windowEntry
}

type windowEntry struct {
	tokens  int64
	efforts []string
	at      time.Time
	retry   time.Time
	looking bool
}

func (w *modelWindows) entryLocked(query ModelQuery) *windowEntry {
	if w.entries == nil {
		w.entries = make(map[ModelQuery]*windowEntry)
	}
	entry := w.entries[query]
	if entry == nil {
		entry = &windowEntry{}
		w.entries[query] = entry
	}
	return entry
}

func (w *modelWindows) remember(query ModelQuery, info provider.ModelInfo, at time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	entry := w.entryLocked(query)
	entry.tokens, entry.efforts, entry.at, entry.retry = 0, slices.Clone(info.ReasoningEfforts), at, time.Time{}
	if info.ContextWindowTokens != nil {
		entry.tokens = *info.ContextWindowTokens
	}
}

func (w *modelWindows) efforts(query ModelQuery) ([]string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	entry := w.entries[query]
	if entry == nil || entry.at.IsZero() || entry.efforts == nil {
		return nil, false
	}
	return slices.Clone(entry.efforts), true
}

func KnowEfforts(ctx context.Context, e *Engine, request Request) {
	backend, err := e.routes.Backend(ctx, request.Provider, request.Auth)
	if err != nil {
		return
	}
	if _, inspects := backend.(provider.ModelInspector); inspects {
		keptLookup(ctx, e, nil, request)
	}
}

func (e *Engine) runWindow(ctx context.Context, j *journal, request Request, backend provider.Backend) ModelWindow {
	if request.ContextWindowTokens > 0 {
		return ModelWindow{Tokens: request.ContextWindowTokens, Source: "request"}
	}
	if _, inspects := backend.(provider.ModelInspector); inspects {
		return e.keptWindow(ctx, j, request)
	}
	if named, ok := backend.(provider.NameDescriber); ok {
		if info := named.DescribeName(request.Model); info.ContextWindowTokens != nil {
			return knownWindow(*info.ContextWindowTokens, "name")
		}
	}
	return ModelWindow{}
}

func (e *Engine) keptWindow(ctx context.Context, j *journal, request Request) ModelWindow {
	source := "kept"
	if keptLookup(ctx, e, j, request) {
		source = "lookup"
	}
	w := &e.windows
	w.mu.Lock()
	defer w.mu.Unlock()
	return knownWindow(w.entryLocked(ModelQuery{request.Provider, request.Auth, request.Model}).tokens, source)
}

func keptLookup(ctx context.Context, e *Engine, j *journal, request Request) bool {
	query := ModelQuery{request.Provider, request.Auth, request.Model}
	w := &e.windows
	w.mu.Lock()
	entry := w.entryLocked(query)
	now := e.now()
	if entry.looking || !entry.at.IsZero() && now.Sub(entry.at) < windowFreshFor || now.Before(entry.retry) {
		w.mu.Unlock()
		return false
	}
	entry.looking = true
	w.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, waitOr(e.waits.windowLookup, windowLookupTimeout))
	_, err := e.describeModel(ctx, query, request, j, false)
	cancel()
	w.mu.Lock()
	defer w.mu.Unlock()
	entry.looking = false
	if err != nil {
		entry.retry = e.now().Add(windowLookupBackoff)
		return false
	}
	return true
}

func waitOr(test, production time.Duration) time.Duration {
	if test > 0 {
		return test
	}
	return production
}

func knownWindow(tokens int64, source string) ModelWindow {
	if tokens <= 0 {
		return ModelWindow{}
	}
	return ModelWindow{Tokens: tokens, Source: source}
}
