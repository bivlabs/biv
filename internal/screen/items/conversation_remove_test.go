package items_test

import (
	"encoding/json"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
)

func conversationRemoveItem(t *testing.T, state p.ItemState, action string, done bool, until *time.Time) p.Item {
	t.Helper()
	output, err := json.Marshal(map[string]any{"action": action, "done": done, "until": until,
		"conversation": map[string]any{"id": "c1", "title": "Shop page", "turns": 3}})
	if err != nil {
		t.Fatal(err)
	}
	return p.Item{ID: "step", Kind: p.ItemTool, State: state, Display: p.Display{Title: "Removing", Done: "Removed"},
		Detail: &p.ItemDetail{Tool: "remove_conversation", Output: string(output)}}
}

func TestConversationRemoveStepDrawsTheLookPart(t *testing.T) {
	until := time.Date(2026, 3, 9, 9, 0, 0, 0, time.UTC)
	for _, lang := range []string{"en", "ko"} {
		words := parts.Words(lang)
		th, l := theme.Resolve(colorprofile.ASCII, true), parts.Measure(80, 24)
		r := items.Renderer{Evidence: words.Evidence, Copy: words, Language: lang}
		for _, tc := range []struct {
			action    string
			outcome   parts.ConversationRemoveOutcome
			restoreBy time.Time
		}{
			{"remove", parts.ConversationRemoved, until.Local()},
			{"restore", parts.ConversationRestored, time.Time{}},
			{"delete_now", parts.ConversationDeleted, time.Time{}},
		} {
			i := conversationRemoveItem(t, p.ItemCompleted, tc.action, true, &until)
			if tc.action != "remove" {
				i = conversationRemoveItem(t, p.ItemCompleted, tc.action, true, nil)
			}
			got, ok := items.ConversationRemoval(i)
			if !ok || got.Outcome != tc.outcome || got.Title != "Shop page" || !got.RestoreBy.Equal(tc.restoreBy) {
				t.Fatalf("%s %s: %+v %t", lang, tc.action, got, ok)
			}
			want := parts.ConversationRemoveLine(parts.Frame{Layout: l, Theme: th, Copy: words}, got)
			if line := r.Render(i, l, th); want == "" || line != want {
				t.Fatalf("%s %s: drew %q, want the look part %q", lang, tc.action, line, want)
			}
		}
	}
	for _, i := range []p.Item{
		conversationRemoveItem(t, p.ItemCompleted, "remove", false, nil),
		conversationRemoveItem(t, p.ItemCompleted, "find", true, nil),
		conversationRemoveItem(t, p.ItemFailed, "remove", true, &until),
		conversationRemoveItem(t, p.ItemRunning, "remove", true, &until),
	} {
		if got, ok := items.ConversationRemoval(i); ok {
			t.Fatalf("a step that changed nothing drew %+v", got)
		}
	}
}
