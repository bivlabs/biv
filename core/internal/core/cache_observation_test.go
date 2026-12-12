package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCacheObservationDistinguishesAppendedAndReplacedMessagePrefixes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		compact bool
		cache   provider.CachePolicy
	}{
		{"append", false, provider.CacheReuse},
		{"replace", true, provider.CacheReuse},
		{"provider-default", false, provider.CacheProviderDefault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := request(t)
			input.MaxTurns, input.Cache = 2, tc.cache
			if tc.compact {
				input.CompactAtTokens = 1
			}
			var calls atomic.Int32
			captured := make(chan provider.Input, 2)
			capturedSummary := make(chan provider.Input, 1)
			adapter := compactBackend{
				backend: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
					captured <- in
					if calls.Add(1) == 1 {
						tokens, output := int64(100), int64(5)
						return provider.Turn{Usage: provider.Usage{Known: true,
							Normalized: &provider.TokenUsage{TotalInputTokens: &tokens, OutputTokens: &output}},
							ToolCalls: []provider.ToolCall{{ID: "list", Name: "list_files", Arguments: json.RawMessage(`{"path":"."}`)}}}, nil
					}
					return provider.Turn{Text: "done"}, nil
				}},
				compact: func(_ context.Context, in provider.Input) (provider.Compacted, error) {
					if !tc.compact {
						return provider.Compacted{}, fmt.Errorf("unexpected compaction")
					}
					capturedSummary <- in
					return provider.Compacted{Messages: []provider.Message{{Role: provider.User, Content: "replacement summary"}}}, nil
				},
			}
			engine := budgetEngine(t, adapter)
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatal(final)
			}
			_, events, _, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			type observation struct {
				MessagesSHA256         string `json:"messages_sha256"`
				CacheKeySHA256         string `json:"cache_key_sha256"`
				PreviousMessagesSHA256 string `json:"previous_messages_sha256"`
				PreviousPrefixRetained *bool  `json:"previous_prefix_retained"`
				CommonPrefixBytes      int    `json:"common_message_prefix_bytes"`
			}
			var observed []observation
			var summaryObserved []*core.ModelRequest
			for _, event := range events {
				if event.ModelRequest != nil {
					if event.Purpose == "compaction" {
						if event.Kind != "compaction_started" {
							t.Fatalf("compaction observation has the wrong event kind: %+v", event)
						}
						summaryObserved = append(summaryObserved, event.ModelRequest)
						continue
					}
					raw, err := json.Marshal(event.ModelRequest)
					if err != nil {
						t.Fatal(err)
					}
					var item observation
					if err := json.Unmarshal(raw, &item); err != nil {
						t.Fatal(err)
					}
					observed = append(observed, item)
				}
			}
			if len(observed) != 2 {
				t.Fatalf("request observations = %d, want 2", len(observed))
			}
			if tc.compact {
				if len(summaryObserved) != 1 {
					t.Fatalf("compaction observations = %d, want 1", len(summaryObserved))
				}
				actual := <-capturedSummary
				body, err := json.Marshal(actual.Messages)
				if err != nil {
					t.Fatal(err)
				}
				if summaryObserved[0].MessagesSHA256 != fmt.Sprintf("%x", sha256.Sum256(body)) ||
					summaryObserved[0].SystemSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(actual.System))) {
					t.Fatal("compaction observation differs from the actual input")
				}
			} else if len(summaryObserved) != 0 {
				t.Fatal("a generation-only run fabricated a compaction observation")
			}
			first, second := <-captured, <-captured
			before, err := json.Marshal(first.Messages)
			if err != nil {
				t.Fatal(err)
			}
			after, err := json.Marshal(second.Messages)
			if err != nil {
				t.Fatal(err)
			}
			firstHash := fmt.Sprintf("%x", sha256.Sum256(before))
			wantKey := ""
			if tc.cache == provider.CacheReuse {
				wantKey = fmt.Sprintf("%x", sha256.Sum256([]byte(first.CacheKey)))
			}
			a, b := observed[0], observed[1]
			if a.MessagesSHA256 != firstHash || b.MessagesSHA256 != fmt.Sprintf("%x", sha256.Sum256(after)) ||
				a.CacheKeySHA256 != wantKey || b.CacheKeySHA256 != wantKey ||
				a.PreviousPrefixRetained != nil || b.PreviousMessagesSHA256 != firstHash ||
				b.PreviousPrefixRetained == nil || *b.PreviousPrefixRetained == tc.compact {
				t.Fatalf("actual context change was not distinguishable: %+v", observed)
			}
			if !tc.compact && b.CommonPrefixBytes != len(before)-1 ||
				tc.compact && b.CommonPrefixBytes >= len(before)-1 {
				t.Fatalf("incorrect canonical prefix byte count: %+v", b)
			}
		})
	}
}
