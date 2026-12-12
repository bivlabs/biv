package core_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type lookupBackend struct {
	backend
	window    int64
	describes *atomic.Int32
	refusal   error
	stalling  bool
	entered   chan struct{}
}

func (b lookupBackend) DescribeModel(ctx context.Context, model string, _ provider.Credential) (provider.ModelInfo, error) {
	b.describes.Add(1)
	if b.entered != nil {
		b.entered <- struct{}{}
	}
	switch {
	case b.stalling:
		<-ctx.Done()
		return provider.ModelInfo{}, ctx.Err()
	case b.refusal != nil:
		return provider.ModelInfo{}, b.refusal
	}
	return b.info(model), nil
}

func (b lookupBackend) ModelCatalog(context.Context, provider.Credential) (provider.ModelCatalog, error) {
	return provider.ModelCatalog{Provider: provider.OpenAI, Auth: provider.APIKey,
		Models: []provider.ModelInfo{b.info("fixture")}, Native: []byte(`{}`)}, nil
}

func (b lookupBackend) info(model string) provider.ModelInfo {
	window, output := b.window, int64(1_000)
	return provider.ModelInfo{Model: model, RequestedModel: model, Native: []byte(`{}`), Lifecycle: "retired",
		ContextWindowTokens: &window, MaxContextWindowTokens: &window, MaxOutputTokens: &output}
}

func noModelRecord(r *http.Request) (*http.Response, bool) {
	if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/v1/models/") && r.URL.Path != "/backend-api/codex/models" {
		return nil, false
	}
	return &http.Response{StatusCode: http.StatusNotFound, Request: r, Header: http.Header{},
		Body: io.NopCloser(strings.NewReader(`{"error":{"type":"not_found_error","message":"model not found"}}`))}, true
}

type namedBackend struct {
	backend
	window int64
}

func (b namedBackend) DescribeName(model string) provider.ModelInfo {
	info := provider.ModelInfo{Model: model, RequestedModel: model, Native: []byte(`{}`)}
	if b.window > 0 {
		window := b.window
		info.ContextWindowTokens = &window
	}
	return info
}

func windowEngine(t *testing.T, clock func() time.Time, wrap func(backend) provider.Backend) (*core.Engine, core.Request, chan int) {
	t.Helper()
	input := request(t)
	calls, _ := readsOf(t, input.Workspace, 200_000)
	asked := make(chan int, 8)
	reader := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if len(in.Messages) == 1 {
			asked <- in.MaxTokens
			return provider.Turn{ToolCalls: calls}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{}, Clock: clock,
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: wrap(reader)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	return engine, input, asked
}

func windowedRun(t *testing.T, engine *core.Engine, input core.Request, id string, maxTokens int) (*core.ModelWindow, int) {
	t.Helper()
	input.RequestID, input.MaxTokens = id, maxTokens
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("%s did not complete: %s %s", id, final.State, final.Error)
	}
	return modelWindowOf(t, engine, run.ID), keptBytes(t, engine, run.ID)
}

func keptBytes(t *testing.T, engine *core.Engine, id core.RunID) int {
	t.Helper()
	kept := 0
	for _, decision := range foldDecisions(t, engine, id) {
		kept += decision.KeptBytes
	}
	return kept
}

func modelWindowOf(t *testing.T, engine *core.Engine, id core.RunID) *core.ModelWindow {
	t.Helper()
	_, events, _, err := engine.Snapshot(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	var window *core.ModelWindow
	for _, event := range events {
		if event.Kind != "model_window" {
			continue
		}
		if window != nil || event.ModelWindow == nil {
			t.Fatalf("the run journaled its window twice or without one: %+v", event)
		}
		window = event.ModelWindow
	}
	return window
}

func clockAt(seconds *atomic.Int64) func() time.Time {
	seconds.Store(time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC).Unix())
	return func() time.Time { return time.Unix(seconds.Load(), 0) }
}

const windowShare = 12_000 * 3

func TestAnExplicitOutputLimitFoldsByAWindowLookedUpOncePerProcess(t *testing.T) {
	var now atomic.Int64
	describes := new(atomic.Int32)
	engine, input, asked := windowEngine(t, clockAt(&now), func(reader backend) provider.Backend {
		return lookupBackend{backend: reader, window: 100_000, describes: describes}
	})
	for i, source := range []string{"lookup", "kept"} {
		window, kept := windowedRun(t, engine, input, fmt.Sprintf("run-%d", i), 4_000)
		if window == nil || *window != (core.ModelWindow{Tokens: 100_000, Source: source}) || kept == 0 || kept > windowShare {
			t.Fatalf("run %d folded by %+v keeping %d bytes; want the window from %s and at most %d bytes", i, window, kept, source, windowShare)
		}
		if limit := <-asked; limit != 4_000 {
			t.Fatalf("a model_limits rule replaced the explicit output limit with %d", limit)
		}
	}
	if n := describes.Load(); n != 1 {
		t.Fatalf("two runs looked the window up %d times", n)
	}
	now.Add(int64(24 * time.Hour / time.Second))
	if window, _ := windowedRun(t, engine, input, "a-day-later", 4_000); window == nil || window.Source != "lookup" || describes.Load() != 2 {
		t.Fatalf("a day-old window was not looked up again: %+v after %d lookups", window, describes.Load())
	}
	<-asked
}

func TestAFailedOrSlowWindowLookupLeavesTheByteRule(t *testing.T) {
	t.Run("failed", func(t *testing.T) {
		var now atomic.Int64
		describes := new(atomic.Int32)
		engine, input, asked := windowEngine(t, clockAt(&now), func(reader backend) provider.Backend {
			return lookupBackend{backend: reader, window: 100_000, describes: describes, refusal: errors.New("model lookup failed")}
		})
		for _, id := range []string{"failed-lookup", "within-the-backoff"} {
			if window, kept := windowedRun(t, engine, input, id, 4_000); window != nil || kept != 0 || describes.Load() != 1 {
				t.Fatalf("%s folded by %+v keeping %d bytes after %d lookups", id, window, kept, describes.Load())
			}
			<-asked
		}
		now.Add(int64(5 * time.Minute / time.Second))
		if windowedRun(t, engine, input, "after-the-backoff", 4_000); describes.Load() != 2 {
			t.Fatalf("no lookup after the backoff: %d lookups", describes.Load())
		}
		<-asked
	})
	t.Run("rate limited", func(t *testing.T) {
		describes := new(atomic.Int32)
		engine, input, asked := windowEngine(t, nil, func(reader backend) provider.Backend {
			return lookupBackend{backend: reader, window: 100_000, describes: describes,
				refusal: &provider.HTTPError{Status: http.StatusTooManyRequests, RetryAfter: time.Hour, HasRetryAfter: true}}
		})
		if window, kept := windowedRun(t, engine, input, "limited-lookup", 4_000); window != nil || kept != 0 || describes.Load() != 1 {
			t.Fatalf("a rate-limited lookup folded by %+v keeping %d bytes after %d lookups", window, kept, describes.Load())
		}
		<-asked
	})
	t.Run("slow", func(t *testing.T) {
		describes, entered := new(atomic.Int32), make(chan struct{}, 2)
		engine, input, asked := windowEngine(t, nil, func(reader backend) provider.Backend {
			return lookupBackend{backend: reader, window: 100_000, describes: describes, stalling: true, entered: entered}
		})
		core.ShortenWindowLookupForTest(engine, time.Second)
		var runs []core.RunID
		for _, id := range []string{"stalled", "joining"} {
			input.RequestID, input.MaxTokens = id, 4_000
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			runs = append(runs, run.ID)
			if id == "stalled" {
				select {
				case <-entered:
				case <-time.After(10 * time.Second):
					t.Fatal("the first run never looked its window up")
				}
			}
		}
		for range runs {
			select {
			case <-asked:
			case <-time.After(15 * time.Second):
				t.Fatal("a stalled lookup held a run past its timeout")
			}
		}
		for _, id := range runs {
			final := completed(t, engine, id)
			if window := modelWindowOf(t, engine, id); final.State != core.Completed || window != nil || keptBytes(t, engine, id) != 0 {
				t.Fatalf("a run whose lookup stalled ended %s (%s) folding by %+v", final.State, final.Error, window)
			}
		}
		if n := describes.Load(); n != 1 {
			t.Fatalf("a run repeated a lookup already under way: %d lookups", n)
		}
	})
}

func TestAWindowDescribedAnywayOrByNameNeedsNoLookup(t *testing.T) {
	keptWindow := func(t *testing.T, engine *core.Engine, input core.Request, asked chan int, describes *atomic.Int32, want int32) {
		t.Helper()
		window, kept := windowedRun(t, engine, input, "explicit", 4_000)
		if window == nil || *window != (core.ModelWindow{Tokens: 100_000, Source: "kept"}) || kept == 0 || kept > windowShare || describes.Load() != want {
			t.Fatalf("folded by %+v keeping %d bytes after %d lookups", window, kept, describes.Load())
		}
		<-asked
	}
	t.Run("a run that looks its model up", func(t *testing.T) {
		describes := new(atomic.Int32)
		engine, input, asked := windowEngine(t, nil, func(reader backend) provider.Backend {
			return lookupBackend{backend: reader, window: 100_000, describes: describes}
		})
		if window, _ := windowedRun(t, engine, input, "inspecting", 0); window == nil || *window != (core.ModelWindow{Tokens: 100_000, Source: "model_info"}) {
			t.Fatalf("the inspecting run folded by %+v", window)
		}
		<-asked
		keptWindow(t, engine, input, asked, describes, 1)
	})
	t.Run("the catalog", func(t *testing.T) {
		describes := new(atomic.Int32)
		engine, input, asked := windowEngine(t, nil, func(reader backend) provider.Backend {
			return lookupBackend{backend: reader, window: 100_000, describes: describes}
		})
		if _, err := engine.ModelCatalog(t.Context(), core.ModelCatalogQuery{Provider: provider.OpenAI, Auth: provider.APIKey}); err != nil {
			t.Fatal(err)
		}
		keptWindow(t, engine, input, asked, describes, 0)
	})
	t.Run("the request's own", func(t *testing.T) {
		engine, input, asked := windowEngine(t, nil, func(reader backend) provider.Backend {
			window := int64(100_000)
			return modelBackend{info: provider.ModelInfo{Model: "fixture", RequestedModel: "fixture", Native: []byte(`{}`), ContextWindowTokens: &window},
				countingBackend: countingBackend{kind: provider.ProviderCount, compactBackend: compactBackend{backend: reader},
					count: func(context.Context, provider.Input) (provider.TokenCount, error) {
						return provider.TokenCount{InputTokens: 80, Kind: provider.ProviderCount}, nil
					}}}
		})
		input.ContextWindowTokens = 50_000
		if window, kept := windowedRun(t, engine, input, "requested", 4_000); window == nil ||
			*window != (core.ModelWindow{Tokens: 50_000, Source: "request"}) || kept == 0 || kept > 5_750*3 {
			t.Fatalf("a run with context_window_tokens folded by %+v keeping %d bytes", window, kept)
		}
		<-asked
	})
	t.Run("by name", func(t *testing.T) {
		for _, named := range []int64{100_000, 0} {
			engine, input, asked := windowEngine(t, nil, func(reader backend) provider.Backend {
				return namedBackend{backend: reader, window: named}
			})
			window, kept := windowedRun(t, engine, input, "named", 4_000)
			if named == 0 && (window != nil || kept != 0) ||
				named > 0 && (window == nil || *window != (core.ModelWindow{Tokens: named, Source: "name"}) || kept == 0 || kept > windowShare) {
				t.Fatalf("a route describing %d tokens by name folded by %+v keeping %d bytes", named, window, kept)
			}
			<-asked
		}
	})
}

type limitedBackend struct {
	namedBackend
	limit int
}

func (b limitedBackend) MaxToolResultBytes() int { return b.limit }

func TestARouteThatLimitsToolResultsFoldsEachWithinItsLimit(t *testing.T) {
	for _, test := range []struct {
		name        string
		window      int64
		limit       int
		least, most int
	}{
		{"byte rule", 0, 100_000, 1, 16 << 10},
		{"token rule", 100_000, 20_000, 16<<10 + 1, 20_000},
	} {
		t.Run(test.name, func(t *testing.T) {
			engine, input, asked := windowEngine(t, nil, func(reader backend) provider.Backend {
				return limitedBackend{namedBackend: namedBackend{backend: reader, window: test.window}, limit: test.limit}
			})
			if _, kept := windowedRun(t, engine, input, "limited", 4_000); kept < test.least || kept > test.most {
				t.Fatalf("the 200 KB result kept %d bytes; want %d to %d", kept, test.least, test.most)
			}
			<-asked
		})
	}
}
