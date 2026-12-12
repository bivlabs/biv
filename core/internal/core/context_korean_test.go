package core_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

const koreanWork = "한국어로 남긴 이전 작업 기록\n"

func windowTokens(in provider.Input) int64 {
	text := in.System
	for _, message := range in.Messages {
		text += message.Content
		for _, call := range message.ToolCalls {
			text += string(call.Arguments)
		}
	}
	tools, _ := json.Marshal(in.Tools)
	var wide, narrow int64
	for _, r := range text + string(tools) {
		if r < utf8.RuneSelf {
			narrow++
		} else {
			wide++
		}
	}
	return wide + (narrow+3)/4
}

func TestKoreanTextFitsTheModelWindowAtEveryEstimate(t *testing.T) {
	const window = 100_000
	threshold := int64(window - core.DefaultCompactionReserveTokens)
	t.Run("a session moved to a smaller window", func(t *testing.T) {
		moved := moveSession(t, window, strings.Repeat(koreanWork, 2200))
		if moved.trigger != "route_window" || moved.checkpoint != "handoff_summary" || moved.compactions != 0 || len(moved.prompts) < 2 {
			t.Fatalf("the new model did not summarize the Korean history in parts: trigger %q, checkpoint %q, %d native, %d parts",
				moved.trigger, moved.checkpoint, moved.compactions, len(moved.prompts))
		}
		if moved.largest > threshold {
			t.Fatalf("a call to the moved model got about %d tokens, over its %d-token threshold", moved.largest, threshold)
		}
	})
	t.Run("tool results since the last report", func(t *testing.T) {
		input := request(t)
		input.MaxTokens, input.MaxTurns = 0, 3
		lines := map[int32]int{1: 780, 2: 850}
		var mu sync.Mutex
		var calls []int64
		engine, _, record := automaticEngine(t, input, window, func(n int32, in provider.Input) (provider.Turn, error) {
			tokens := windowTokens(in)
			mu.Lock()
			calls = append(calls, tokens)
			mu.Unlock()
			if lines[n] == 0 {
				return provider.Turn{Text: "done"}, nil
			}
			var reads []provider.ToolCall
			for part := 1; part <= 4; part++ {
				reads = append(reads, provider.ToolCall{ID: fmt.Sprintf("read-%d-%d", n, part), Name: "read_file",
					Arguments: json.RawMessage(fmt.Sprintf(`{"path":"turn%d-part%d.txt"}`, n, part))})
			}
			return provider.Turn{ToolCalls: reads, Usage: reported(tokens)}, nil
		})
		for n, count := range lines {
			for part := 1; part <= 4; part++ {
				name := filepath.Join(input.Workspace, fmt.Sprintf("turn%d-part%d.txt", n, part))
				if err := os.WriteFile(name, []byte(strings.Repeat(koreanWork, count)), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		run, err := engine.Submit(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		final := completed(t, engine, run.ID)
		mu.Lock()
		defer mu.Unlock()
		if final.State != core.Completed || record.count.Load() != 1 || record.reason.Load() != "reported_tokens" || len(calls) != 3 {
			t.Fatalf("the second turn's Korean tool results did not compact the first before the next call: %s %s, %d compactions, calls %v",
				final.State, final.Error, record.count.Load(), calls)
		}
		if calls[2] > threshold {
			t.Fatalf("the call after the second turn got about %d tokens, over the %d-token threshold", calls[2], threshold)
		}
	})
}
