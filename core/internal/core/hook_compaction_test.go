package core_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCompactHooksSurroundOneDecisionNotEachCutOrChunk(t *testing.T) {
	const extra = "preserve the fixture identifiers"
	for _, path := range []string{"native retry", "handoff", "overflow", "failed", "legacy"} {
		t.Run(path, func(t *testing.T) {
			q := request(t)
			q.MaxTokens = 0
			var native, summaries atomic.Int32
			adapter := windowBackend{windows: map[string]int64{"fixture": 1_000_000, "moved": 40_000},
				compactBackend: compactBackend{
					backend: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
						if strings.HasPrefix(in.System, "You are handing a working session over") {
							summaries.Add(1)
							if !strings.HasSuffix(in.System, extra) {
								return provider.Turn{}, errors.New("missing hook instructions in summary")
							}
							return provider.Turn{Text: "short summary"}, nil
						}
						if strings.Contains(in.System, extra) {
							return provider.Turn{}, errors.New("hook instructions leaked into generation")
						}
						return provider.Turn{Text: "answer"}, nil
					}},
					compact: func(_ context.Context, in provider.Input) (provider.Compacted, error) {
						n := native.Add(1)
						if strings.HasSuffix(in.System, extra) != (path != "legacy") {
							return provider.Compacted{}, errors.New("wrong hook instructions in native compaction")
						}
						if path == "failed" {
							return provider.Compacted{}, provider.ErrCompaction
						}
						text := "short native summary"
						if path == "native retry" && n == 1 || path == "overflow" {
							text = strings.Repeat("x", 160_000)
						}
						return provider.Compacted{Messages: []provider.Message{{Role: provider.User, Content: text}}}, nil
					},
				}}
			e, _ := hookEngine(t, adapter, admittedHooks{
				{Event: hooks.PreCompact, Origin: hooks.User, Timeout: 2 * time.Second,
					Command: captureHook + `printf '%s' '{"decision":"deny","additionalContext":"` + extra + `"}'`},
				{Event: hooks.PostCompact, Origin: hooks.User, Timeout: 2 * time.Second, Command: captureHook + `exit 2`},
			})
			for i := range 3 {
				q.Prompt, q.RequestID = strings.Repeat("line of earlier work\n", 2400), fmt.Sprintf("seed-%d", i)
				r := completed(t, e, hookSubmit(t, e, q).ID)
				if r.State != core.Completed {
					t.Fatal(r.Error)
				}
				q.SessionID = r.SessionID
			}
			q.Prompt, q.RequestID, q.ContextBytes = "continue", "summary", 110_000
			if path != "legacy" {
				q.Loop.Version = 1
			}
			if path == "handoff" {
				q.Model, q.AllowRouteChange = "moved", true
			}
			if path == "failed" || path == "legacy" {
				q.Compact = true
			}
			r := completed(t, e, hookSubmit(t, e, q).ID)
			seen := hookInputs(t, q.Workspace)
			if path == "failed" {
				if r.State != core.Failed || native.Load() != 1 || len(seen) != 1 || seen[0].Event != hooks.PreCompact || seen[0].Trigger != "manual" {
					t.Fatalf("failed decision: state %v, native %d, hooks %+v", r.State, native.Load(), seen)
				}
				return
			}
			if r.State != core.Completed {
				t.Fatal(r.Error)
			}
			if path == "legacy" {
				if len(seen) != 0 || native.Load() != 1 {
					t.Fatalf("legacy native calls %d, hooks %+v", native.Load(), seen)
				}
				return
			}
			if len(seen) != 2 || seen[0].Event != hooks.PreCompact || seen[1].Event != hooks.PostCompact ||
				seen[0].Trigger != "auto" || seen[1].Reason != seen[0].Reason {
				t.Fatalf("compaction hook deliveries: %+v", seen)
			}
			n, s := native.Load(), summaries.Load()
			if path == "native retry" && (n != 2 || s != 0) || path == "handoff" && (n != 0 || s < 2) ||
				path == "overflow" && (n != 2 || s == 0) {
				t.Fatalf("wrong path: %d native, %d summary calls", n, s)
			}
		})
	}
}
