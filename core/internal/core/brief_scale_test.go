package core

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestBriefScaleRequiredOnChangeAndPlan(t *testing.T) {
	for _, kind := range []string{"change", "plan_only"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			e := quarantineToolEngine(t)
			run := Run{ID: "scale", State: Running, Request: Request{Workspace: t.TempDir(), Mode: "work", Loop: LoopRequest{Version: 1}}}
			j := aarJournal(t, run)
			e.runs[run.ID] = &activeRun{ctx: ctx, journal: j}
			r, _ := e.runExecutor(ctx, j, run, run.Request)
			brief := `{"kind":"` + kind + `","goal":"edit","for_whom":"owner","done_when":["edited"],"files_estimate":1`
			recorded := func() (uint64, uint64) {
				j.mu.Lock()
				defer j.mu.Unlock()
				return j.log.Count(), j.index.loop.brief
			}
			before, _ := recorded()
			if _, err := r.loopTool(ctx, provider.ToolCall{Name: "set_brief", Arguments: []byte(brief + `}`)}); !errors.Is(err, tools.ErrArguments) {
				t.Fatalf("brief without a scale: %v", err)
			}
			if count, at := recorded(); count != before || at != 0 {
				t.Fatalf("brief without a scale was recorded: %d events, brief at %d", count-before, at)
			}
			if _, err := r.loopTool(ctx, provider.ToolCall{Name: "set_brief", Arguments: []byte(brief + `,"scale":"small_change"}`)}); err != nil {
				t.Fatal(err)
			}
			if _, at := recorded(); at == 0 {
				t.Fatal("brief with its scale was not recorded")
			}
		})
	}
}
