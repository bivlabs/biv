package core_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func newWebQuoteFixture(t *testing.T) *recordFixture {
	t.Helper()
	f := &recordFixture{workspace: request(t).Workspace, release: make(chan struct{})}
	f.engine = budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		prompt := in.Messages[0].Content
		switch {
		case prompt == "extract":
			f.mu.Lock()
			defer f.mu.Unlock()
			return provider.Turn{Text: f.reply}, nil
		case strings.HasPrefix(prompt, "agent says: "):
			return provider.Turn{Text: strings.TrimPrefix(prompt, "agent says: ")}, nil
		case strings.HasPrefix(prompt, "web: "):
			read, reply, _ := strings.Cut(strings.TrimPrefix(prompt, "web: "), " ||| ")
			if len(in.Messages) == 1 {
				arguments, err := json.Marshal(map[string]string{"url": read})
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "web-read", Name: "read_source", Arguments: arguments}}}, err
			}
			return provider.Turn{Text: reply}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	return f
}

func (f *recordFixture) webReply(t *testing.T, read, reply string) (core.RunID, core.Event) {
	t.Helper()
	run := f.submit(t, func(r *core.Request) { r.Prompt, r.Mode, r.Research = "web: "+read+" ||| "+reply, "plan", true })
	if final := completed(t, f.engine, run.ID); final.State != core.Completed {
		t.Fatalf("web run ended %s: %s", final.State, final.Error)
	}
	runEvent(t, f.engine, run.ID, func(e core.Event) bool {
		return e.Message != nil && e.Message.Role == provider.ToolRole && strings.Contains(e.Message.Content, `"requested_url"`)
	})
	return run.ID, runEvent(t, f.engine, run.ID, func(e core.Event) bool {
		return e.Message != nil && e.Message.Role == provider.Assistant && e.Message.Content == reply
	})
}

func TestMemoryRecordFactQuotingCopiedWebTextIsHeld(t *testing.T) {
	f := newWebQuoteFixture(t)
	page := "The registry retired the v1 endpoint in March 2026."
	run, reply := f.webReply(t, page,
		"From the changelog: The registry retired the v1 endpoint in March 2026. Our client still calls the v1 endpoint for uploads.")
	fact := func(name, content string, source memory.ExtractionSource) []core.MemoryDecisionItem {
		return f.decide(t, proposed("add", "fact", name, "workspace", "observed", content, source))
	}
	t.Run("copied web text is held", func(t *testing.T) {
		item := expectStatus(t, fact("fact-registry-v1", "The registry retired the v1 endpoint in March 2026.",
			pointAt(run, reply, "The registry retired the v1 endpoint in March 2026")), "held", "")
		if speaker := item.Entry.Metadata.Sources[0].Speaker; speaker != "agent" {
			t.Fatalf("the copied reply changed speaker: %s", speaker)
		}
	})
	t.Run("the reply's own words stay adopted", func(t *testing.T) {
		expectStatus(t, fact("fact-client-uploads", "The client still calls the v1 endpoint for uploads.",
			pointAt(run, reply, "Our client still calls the v1 endpoint for uploads")), "adopted", "")
	})
	t.Run("a quote under the minimum is not matched", func(t *testing.T) {
		expectStatus(t, fact("fact-v1-endpoint", "The v1 endpoint is named in the changelog.",
			pointAt(run, reply, "the v1 endpoint")), "adopted", "")
	})
	t.Run("another run's web result does not count", func(t *testing.T) {
		other, said := f.said(t, "agent says: "+page, nil)
		echo := runEvent(t, f.engine, other, func(e core.Event) bool {
			return e.Message != nil && e.Message.Role == provider.Assistant && e.Sequence > said.Sequence
		})
		expectStatus(t, fact("fact-registry-echo", "The registry retired the v1 endpoint in March 2026.",
			pointAt(other, echo, "The registry retired the v1 endpoint in March 2026")), "adopted", "")
	})
	t.Run("whitespace differences still match", func(t *testing.T) {
		spaced, spacedReply := f.webReply(t, "The mirror moved to\n  a new host on 2 May.", "Noted: The  mirror moved to a new host on 2 May.")
		expectStatus(t, fact("fact-mirror-host", "The mirror moved to a new host on 2 May.",
			pointAt(spaced, spacedReply, "The  mirror moved to a new host on 2 May")), "held", "")
	})
}
