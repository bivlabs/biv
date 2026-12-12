package service_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

const (
	voiceWeeklyPrompt = "from now on, do the weekly report like this: first the totals, then the changes"
	voiceWeeklyValue  = "do the weekly report like this: first the totals, then the changes"
	voiceWeeklyID     = "preference-weekly-report"
	voiceCasualPrompt = "반말로 해 줘"
)

var voiceKept = []struct{ name, prompt, value, id string }{
	{"korean", "앞으로 보고서는 표로 정리해 줘", "보고서는 표로 정리해 줘", "preference-report-table"},
	{"english", "from now on, summarize reports in a table", "summarize reports in a table", "preference-report-table"},
}

type voiceModel struct {
	turnFixture
	calls chan provider.Input
}

func (m voiceModel) Complete(ctx context.Context, in provider.Input, emit func(string) error) (provider.Turn, error) {
	select {
	case m.calls <- in:
	case <-ctx.Done():
		return provider.Turn{}, ctx.Err()
	}
	last := in.Messages[len(in.Messages)-1]
	offered := slices.ContainsFunc(in.Tools, func(t provider.Tool) bool { return t.Name == "memory_update" })
	if last.Role != provider.User || !offered {
		return provider.Turn{Text: "Done."}, nil
	}
	id, content := "", ""
	switch last.Content {
	case voiceWeeklyPrompt:
		id, content = voiceWeeklyID, voiceWeeklyValue
	case voiceCasualPrompt:
		id, content = "preference-voice", "반말로"
	default:
		kept := slices.IndexFunc(voiceKept, func(k struct{ name, prompt, value, id string }) bool { return k.prompt == last.Content })
		if kept < 0 {
			return provider.Turn{Text: "Done."}, nil
		}
		id, content = voiceKept[kept].id, voiceKept[kept].value
	}
	args := fmt.Sprintf(`{"scope":"user","id":%q,"content":%q,"request_id":"voice","expected_revision":0}`, id, content)
	return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "voice-note", Name: "memory_update", Arguments: []byte(args)}}}, nil
}

func newVoiceLife(t *testing.T) *memoryLife {
	t.Helper()
	model := voiceModel{calls: make(chan provider.Input, 128)}
	f := memoryLifeWithBackend(t, true, model)
	f.calls = model.calls
	return f
}

func voiceCalls(f *memoryLife, id core.RunID) []provider.Input {
	var out []provider.Input
	for len(f.calls) > 0 {
		if in := <-f.calls; in.RunID == string(id) {
			out = append(out, in)
		}
	}
	return out
}

func TestVoiceWayOfWorkingKeptForANewConversation(t *testing.T) {
	f := newVoiceLife(t)
	r, seq := f.turn(t, voiceWeeklyPrompt, p.InputTyped)
	if !r.Request.AllowMemoryWrite {
		t.Fatal("the request to keep a way of working got no memory-write grant")
	}
	key := memory.Key{Scope: "user", ID: voiceWeeklyID}
	entry, err := f.s.Engine.ReadMemory(f.tctx, key)
	if err != nil || entry.Content != voiceWeeklyValue || len(entry.Metadata.Sources) != 1 {
		t.Fatal(entry, err)
	}
	if src := entry.Metadata.Sources[0]; src.Speaker != "owner" || src.RunID != string(r.ID) || src.Sequence != seq {
		t.Fatal(src)
	}

	second, _ := f.turnIn(t, f.newThread(t), "make this week's report")
	if second.SessionID == r.SessionID || second.Request.Workspace != r.Request.Workspace {
		t.Fatalf("not a new conversation in the same folder: %s %s", second.SessionID, second.Request.Workspace)
	}
	if second.Request.AllowMemoryWrite {
		t.Fatal("an ordinary turn got a memory-write grant")
	}
	_, events, _, err := f.s.Engine.Snapshot(second.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	pinned := 0
	for _, ev := range events {
		if ev.Kind == "memory_bundle" && ev.Bundle != nil && slices.ContainsFunc(ev.Bundle.Entries, func(e core.BundleEntry) bool { return e.Key == key }) {
			pinned++
		}
	}
	calls := voiceCalls(f, second.ID)
	if pinned != 1 || len(calls) == 0 {
		t.Fatalf("pinned=%d calls=%d", pinned, len(calls))
	}
	for _, in := range calls {
		if !strings.Contains(in.System, voiceWeeklyValue) {
			t.Fatal("the saved way of working is missing from the new conversation's memory")
		}
	}
}

func TestVoiceKeptInTheOwnersWords(t *testing.T) {
	for _, tc := range voiceKept {
		t.Run(tc.name, func(t *testing.T) {
			f := newVoiceLife(t)
			r, seq := f.turn(t, tc.prompt, p.InputTyped)
			if !r.Request.AllowMemoryWrite {
				t.Fatal("the request to keep a way of working got no memory-write grant")
			}
			key := memory.Key{Scope: "user", ID: tc.id}
			entry, err := f.s.Engine.ReadMemory(f.tctx, key)
			if err != nil || entry.Content != tc.value || entry.Metadata.Kind != "explicit" || len(entry.Metadata.Sources) != 1 {
				t.Fatal(entry, err)
			}
			if src := entry.Metadata.Sources[0]; src.Speaker != "owner" || src.Sequence != seq || src.Quote != tc.value {
				t.Fatal(src)
			}
			second, _ := f.turnIn(t, f.newThread(t), "make this week's report")
			if second.SessionID == r.SessionID || second.Request.Workspace != r.Request.Workspace {
				t.Fatalf("not a new conversation in the same folder: %s %s", second.SessionID, second.Request.Workspace)
			}
			calls := voiceCalls(f, second.ID)
			if len(calls) == 0 {
				t.Fatal("no model call")
			}
			for _, in := range calls {
				if !strings.Contains(in.System, `"name":"`+tc.id+`"`) {
					t.Fatal("the kept way of working is missing from the new conversation's memory")
				}
			}
		})
	}
}

func TestVoiceForThisConversationSavesNothing(t *testing.T) {
	f := newVoiceLife(t)
	r, _ := f.turn(t, voiceCasualPrompt, p.InputTyped)
	if r.Request.AllowMemoryWrite {
		t.Fatal("a way of speaking for this conversation got a memory-write grant")
	}
	calls := voiceCalls(f, r.ID)
	if len(calls) == 0 {
		t.Fatal("no model call")
	}
	for _, in := range calls {
		if slices.ContainsFunc(in.Tools, func(t provider.Tool) bool { return t.Name == "memory_update" }) {
			t.Fatal("memory_update offered")
		}
	}
	snap, err := f.s.Engine.SearchMemory(f.tctx, memory.Query{Scope: "all", Workspace: f.ws})
	if err != nil || len(snap.Entries) != 0 {
		t.Fatal(snap.Entries, err)
	}
}
