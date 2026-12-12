package present

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/artifactcheck"
	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present/plainwords"
	"github.com/bivlabs/biv/core/protocol"
)

func TestExplanationIsCheckedBeforeFirstDisplay(t *testing.T) {
	const examples = "SDK. CLI (a way to enter instructions). /tmp/engine/data. “runtime”.\n```sh\nserver\n```"
	for _, mode := range []string{"rewrite", "bad-rewrite", "retained", "observed"} {
		t.Run(mode, func(t *testing.T) {
			p := NewRun(English, nil)
			start := loopStart()
			start.Run.Request.Prompt = "SDK"
			policy := plainwords.Policy{Person: plainwords.Vocabulary{"sdk": true}}
			text := "An endpoint. " + examples
			page := mode == "retained" || mode == "observed"
			if page {
				text = "The endpoint stores it in invented-place.\nYour entries are still there after reopening.\nClearing this site's data erases your entries."
			}
			events := []core.Event{start}
			const id, target = "criterion-12", "result.html"
			if page {
				events = append(events, core.Event{Kind: "brief", Brief: &looprules.Brief{Checks: []artifactcheck.Criterion{{ID: id, Kind: "page", Target: target}}}})
			}
			at := strings.Index(text, "endpoint") + 3
			events = append(events, core.Event{Kind: "text_delta", Text: text[:at]}, core.Event{Kind: "text_delta", Text: text[at:]})
			for _, e := range journal(events...) {
				c := p.Apply(e)
				if e.Kind == "text_delta" && len(c) != 0 {
					t.Fatalf("released fragment at %d: %+v", e.Sequence, c)
				}
			}
			calls := 0
			msg := assistant(text)
			msg.ReplyWords = &plainwords.Notes{Phrases: policy.Prepare(text, func(ids []string) map[string]string {
				calls++
				if !slices.Equal(ids, []string{"endpoint"}) {
					t.Fatalf("findings: %v", ids)
				}
				if mode == "bad-rewrite" {
					return map[string]string{"endpoint": "runtime"}
				}
				if page {
					return map[string]string{"endpoint": "invented-place"}
				}
				return map[string]string{"endpoint": "doorway"}
			})}
			if calls != 1 {
				t.Fatalf("attempts=%d", calls)
			}
			receipt := artifactcheck.Receipt{ID: id, Target: target, Outcome: "pass", Digest: "123", LastWrite: 1, Sequence: 2}
			want := plainwords.Unknown()
			if page {
				want.Reopen = plainwords.Observed{Value: "retained", Source: id}
			}
			if mode == "observed" {
				receipt.Persistence = &artifactcheck.Persistence{Storage: "browser", Loss: "clear_site_data", SourceID: "observation-7"}
				want.Storage = plainwords.Observed{Value: "browser", Source: "observation-7"}
				want.Loss = plainwords.Observed{Value: "clear_site_data", Source: "observation-7"}
			}
			v := core.Event{Kind: "completion_verdict", CompletionVerdict: &looprules.CompletionVerdict{}}
			if page {
				v.CompletionVerdict.Checks = []artifactcheck.Receipt{receipt}
			}
			first := len(events)
			events = journal(append(events, msg, v, state(core.Completed))...)
			var final string
			for _, e := range events[first:] {
				if e.Kind == "completion_verdict" && p.replyFacts(e) != want {
					t.Fatalf("facts=%+v want %+v", p.replyFacts(e), want)
				}
				for _, c := range p.Apply(e) {
					if c.Item == nil || c.Item.Role != protocol.RoleBiv || c.Item.Kind != protocol.ItemMessage {
						continue
					}
					s := c.Item.Text
					if len(policy.IDs(s)) != 0 || strings.Contains(s, "invented-place") || (mode == "retained" && strings.Contains(strings.ToLower(s), "browser")) {
						t.Fatalf("unchecked release: %q", s)
					}
					if page && e.Kind == "message" && s != "" {
						t.Fatal("release before receipt")
					}
					if c.Kind == ItemCompleted {
						final = s
					}
				}
			}
			if final == "" || mode == "rewrite" && (!strings.Contains(final, examples) || !strings.Contains(final, "doorway")) || mode == "bad-rewrite" && !strings.Contains(final, "```sh\nserver\n```") {
				t.Fatalf("lost checked result or literal: %q", final)
			}
			if page {
				lines := 1
				if mode == "observed" {
					lines = 3
				}
				if got := len(strings.Split(final, "\n")); got != lines {
					t.Fatalf("got %d factual lines from %+v", got, want)
				}
			}
			replay, _, _ := Convert(English, events, nil)
			if !reflect.DeepEqual(p.turn, replay) {
				t.Fatal("replay differs from live release")
			}
		})
	}
}
