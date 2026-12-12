package core_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestARunHearsAboutItsSessionsLongRunningProcess(t *testing.T) {
	input := request(t)
	input.Mode, input.AllowExec, input.MaxTurns = "work", true, 0
	var calls atomic.Int32
	var mu sync.Mutex
	var notice string
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "start", Name: "process_start",
				Arguments: json.RawMessage(`{"request_id":"sleeper","argv":["/bin/sleep","30"]}`)}}}, nil
		}
		mu.Lock()
		notice = in.Messages[len(in.Messages)-1].Content
		mu.Unlock()
		return provider.Turn{Text: "done"}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		ProcessNotices: core.ProcessNoticeSchedule{First: time.Nanosecond, Every: time.Hour},
		Backends:       map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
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
	if final.State != core.Completed || !strings.Contains(notice, "has been running") || !strings.Contains(notice, "/bin/sleep 30") ||
		!strings.Contains(notice, "process_cancel") {
		t.Fatalf("run %s; the next turn ended with %q", final.State, notice)
	}
}
