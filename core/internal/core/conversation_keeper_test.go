package core_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type keeperBackend struct {
	backend
	unseen func([]provider.Message) []provider.Message
}

func (b keeperBackend) Unseen(messages []provider.Message) []provider.Message {
	return b.unseen(messages)
}

func TestARouteThatKeepsItsConversationIsBudgetedOnWhatItSends(t *testing.T) {
	for _, test := range []struct {
		name  string
		keeps bool
		state core.State
	}{
		{"kept conversation", true, core.Completed},
		{"whole context", false, core.Failed},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := request(t)
			input.ContextBytes = 12000
			if err := os.WriteFile(filepath.Join(input.Workspace, "note.txt"), bytes.Repeat([]byte("x"), 40000), 0o600); err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			plain := backend{func(context.Context, provider.Input) (provider.Turn, error) {
				if calls.Add(1) == 1 {
					return provider.Turn{Text: strings.Repeat("y", 20000), ToolCalls: readCall("read")}, nil
				}
				return provider.Turn{Text: "done"}, nil
			}}
			var adapter provider.Backend = plain
			if test.keeps {
				adapter = keeperBackend{backend: plain, unseen: func(messages []provider.Message) []provider.Message { return messages[:1] }}
			}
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
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			if final.State != test.state || !test.keeps && (final.Failure == nil || final.Failure.Category != "context_limit") {
				t.Fatalf("run %+v", final)
			}
		})
	}
}
