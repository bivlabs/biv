package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestForkRejectsCorruptPersistedAncestryBeforeExecution(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func([]core.Run) []core.Run
		want   error
	}{
		{"cycle", func(r []core.Run) []core.Run {
			r[0].Request.Fork = &core.ForkReference{RunID: r[1].ID, Sequence: 1}
			return r
		}, core.ErrInvalid},
		{"missing ancestor", func(r []core.Run) []core.Run {
			r[0].Request.Fork = &core.ForkReference{RunID: "missing", Sequence: 1}
			return r
		}, core.ErrNotFound},
		{"future ancestor event", func(r []core.Run) []core.Run {
			r[1].Request.Fork.Sequence = 2
			return r
		}, core.ErrInvalid},
		{"malformed ancestor", func(r []core.Run) []core.Run {
			r[0].Request.Fork = &core.ForkReference{RunID: "../invalid", Sequence: 1}
			return r
		}, core.ErrInvalid},
		{"missing session origin", func(r []core.Run) []core.Run {
			r[1].Request.Fork, r[1].SessionIndex = nil, 2
			return r
		}, core.ErrInvalid},
		{"fork on continuation", func(r []core.Run) []core.Run {
			r[1].SessionIndex = 2
			return r
		}, core.ErrInvalid},
		{"fork with continuation request", func(r []core.Run) []core.Run {
			r[1].Request.SessionID = r[1].SessionID
			return r
		}, core.ErrInvalid},
		{"duplicate session index", func(r []core.Run) []core.Run {
			extra := r[0]
			extra.ID, extra.Request.RequestID = "duplicate", "duplicate"
			r[1].SessionID, r[1].SessionIndex, r[1].Request.Fork = r[0].SessionID, 2, nil
			return append(r, extra)
		}, core.ErrInvalid},
		{"route drift", func(r []core.Run) []core.Run {
			r[0].Request.Model = "changed"
			return r
		}, core.ErrConflict},
		{"child ancestor", func(r []core.Run) []core.Run {
			r[0].ParentRunID, r[0].Depth = "parent", 1
			return r
		}, core.ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := request(t)
			a := core.Run{ID: "a", SessionID: "a-session", SessionIndex: 1, State: core.Completed, Request: input}
			a.Request.RequestID = "a"
			b := a
			b.ID, b.SessionID, b.Request.RequestID = "b", "b-session", "b"
			b.Request.Fork = &core.ForkReference{RunID: a.ID, Sequence: 1}
			runs := tc.change([]core.Run{a, b})
			directory := t.TempDir()
			if err := os.Mkdir(filepath.Join(directory, "runs"), 0700); err != nil {
				t.Fatal(err)
			}
			for _, run := range runs {
				var data bytes.Buffer
				if err := json.NewEncoder(&data).Encode(core.Event{Sequence: 1, RunID: run.ID, Kind: "state", Run: &run}); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(directory, "runs", string(run.ID)+".jsonl"), data.Bytes(), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var calls atomic.Int32
			engine, err := newTestEngine(t, t.Context(), core.Config{Directory: directory, Credentials: credentials{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(context.Context, provider.Input) (provider.Turn, error) {
					calls.Add(1)
					return provider.Turn{Text: "unexpected"}, nil
				}}}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := engine.Close(); err != nil {
					t.Error(err)
				}
			})
			input.RequestID, input.Fork = "rejected", &core.ForkReference{RunID: b.ID, Sequence: 1}
			if _, err := engine.Submit(t.Context(), input); !errors.Is(err, tc.want) {
				t.Fatalf("corruption accepted: got %v, want %v", err, tc.want)
			}
			input.RequestID, input.SessionID, input.Fork, input.ModelLimits = "continue", b.SessionID, nil, true
			if tc.name == "cycle" || tc.name == "missing ancestor" || tc.name == "future ancestor event" || tc.name == "route drift" {
				if _, err := engine.Submit(t.Context(), input); !errors.Is(err, tc.want) {
					t.Fatalf("corrupt branch continuation accepted: %v", err)
				}
			}
			if calls.Load() != 0 || len(engine.List()) != len(runs) {
				t.Fatal("corrupt ancestry launched work")
			}
		})
	}
}
