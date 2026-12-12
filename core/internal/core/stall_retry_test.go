package core_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestARetryAfterAStalledStreamMustStartSoon(t *testing.T) {
	input := request(t)
	input.MaxRetries = 2
	var mu sync.Mutex
	var limits []time.Duration
	adapter := backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
		limit, _ := provider.StartLimit(ctx)
		mu.Lock()
		limits = append(limits, limit)
		attempt := len(limits)
		mu.Unlock()
		if attempt == 1 {
			return provider.Turn{}, errors.Join(provider.ErrStreamIdle, provider.ErrIncompleteStream)
		}
		return provider.Turn{Text: "done"}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		RetryBaseDelay: time.Millisecond, Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, run.ID)
	mu.Lock()
	defer mu.Unlock()
	if final.State != core.Completed || len(limits) != 2 || limits[0] != 0 || limits[1] != provider.StreamRetryStartLimit {
		t.Fatalf("run %s with start limits %v", final.State, limits)
	}
}
