package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type streamingBackend struct{ backend }

func (b streamingBackend) Complete(ctx context.Context, in provider.Input, emit func(string) error) (provider.Turn, error) {
	turn, err := b.complete(ctx, in)
	if turn.Text != "" {
		if emitErr := emit(turn.Text); emitErr != nil {
			return provider.Turn{}, emitErr
		}
	}
	return turn, err
}

func TestModelMeasurementsSurviveReplayAndTrackActualPrefixChanges(t *testing.T) {
	directory := t.TempDir()
	input := request(t)
	input.Instructions = "stable-application-input"
	input.Cache = provider.CacheReuse
	inputs := make(chan provider.Input, 4)
	adapter := streamingBackend{backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		inputs <- in
		return provider.Turn{Text: "done"}, nil
	}}}
	config := core.Config{Directory: directory, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	var observed []core.ModelRequest
	var captured []provider.Input
	var last core.Run
	var lastEvents []core.Event
	for i := range 4 {
		input.RequestID = fmt.Sprintf("observed-%d", i)
		switch i {
		case 2:
			if err := os.WriteFile(filepath.Join(input.Workspace, "AGENTS.md"), []byte("new-workspace-input"), 0600); err != nil {
				t.Fatal(err)
			}
			input.AllowWrite = true
		case 3:
			input.SessionID = ""
			input.Cache = provider.CacheProviderDefault
		}
		run, err := engine.Submit(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		if final := completed(t, engine, run.ID); final.State != core.Completed {
			t.Fatalf("run failed: %+v", final)
		}
		last, lastEvents, _, err = engine.Snapshot(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		var requests, metrics int
		for _, event := range lastEvents {
			if event.ModelRequest != nil {
				requests++
				observed = append(observed, *event.ModelRequest)
				if event.Kind != "model_request" || event.ModelRequest.Turn != 1 {
					t.Fatalf("incorrect request observation: %+v", event)
				}
			}
			if event.ModelMetrics != nil {
				metrics++
				m := event.ModelMetrics
				if event.Kind != "model_metrics" || m.Turn != 1 || !m.Succeeded ||
					m.FirstTextMS == nil || *m.FirstTextMS < 0 || m.DurationMS < *m.FirstTextMS {
					t.Fatalf("incorrect latency observation: %+v", m)
				}
			}
		}
		if requests != 1 || metrics != 1 {
			t.Fatalf("observation counts = %d/%d", requests, metrics)
		}
		captured = append(captured, <-inputs)
		input.SessionID = run.SessionID
	}
	a, b, c, d := observed[0], observed[1], observed[2], observed[3]
	if a.SystemSHA256 != b.SystemSHA256 || a.ToolsSHA256 != b.ToolsSHA256 ||
		a.MessagesJSONBytes >= b.MessagesJSONBytes || b.MessageCount != 3 ||
		b.SystemSHA256 == c.SystemSHA256 || b.ToolsSHA256 == c.ToolsSHA256 ||
		d.Cache != provider.CacheProviderDefault {
		t.Fatalf("stable/changed context was not distinguishable: %+v", observed)
	}
	if len(captured[0].CacheKey) != 64 || captured[0].CacheKey != captured[1].CacheKey ||
		captured[1].CacheKey != captured[2].CacheKey || captured[2].CacheKey == captured[3].CacheKey {
		t.Fatal("cache routing key was not stable within a session and isolated across sessions")
	}
	for i, in := range captured {
		messages, err := json.Marshal(in.Messages)
		if err != nil {
			t.Fatal(err)
		}
		tools, err := json.Marshal(in.Tools)
		if err != nil {
			t.Fatal(err)
		}
		if observed[i].SystemBytes != len(in.System) || observed[i].ToolsJSONBytes != len(tools) ||
			observed[i].MessagesJSONBytes != len(messages) {
			t.Fatal("byte observations differ from the actual core input")
		}
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	_, replay, _, err := engine.Snapshot(last.ID, 0)
	if err != nil || !reflect.DeepEqual(replay, lastEvents) {
		t.Fatalf("measurement replay changed: %v", err)
	}
}

func TestModelMetricsDoNotInventTextLatencyOrSuccess(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			adapter := backend{func(context.Context, provider.Input) (provider.Turn, error) {
				if fail {
					return provider.Turn{}, errors.New("fixture failure")
				}
				return provider.Turn{}, nil
			}}
			engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := engine.Close(); err != nil {
					t.Error(err)
				}
			})
			run, err := engine.Submit(t.Context(), request(t))
			if err != nil {
				t.Fatal(err)
			}
			completed(t, engine, run.ID)
			_, events, _, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			var count int
			for _, event := range events {
				if m := event.ModelMetrics; m != nil {
					count++
					if m.FirstTextMS != nil || m.Succeeded == fail || m.DurationMS < 0 {
						t.Fatalf("invented measurement: %+v", m)
					}
				}
			}
			if count != 1 {
				t.Fatalf("metrics count = %d", count)
			}
		})
	}
}
