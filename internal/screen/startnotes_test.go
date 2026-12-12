package screen

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

func TestStartNotesShowOnceInTheDisplayLanguage(t *testing.T) {
	t.Setenv("BIV_SCREEN", "")
	for _, c := range []struct{ language, note string }{
		{"en", "Biv has been updated to the latest version."},
		{"ko", "Biv가 최신 버전으로 업데이트됐어요."},
	} {
		m := New(Options{Language: c.language, StartNotes: []activation.Note{{Kind: activation.NoteUpdated}}},
			func(i p.Item, _ parts.Layout, _ theme.Theme) string { return i.Text })
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
		frame := ansi.Strip(m.View().Content)
		if strings.Count(frame, c.note) != 1 || !strings.Contains(frame, m.frame.Copy.Start.Headline) || strings.Index(frame, c.note) < strings.Index(frame, m.frame.Copy.Start.Headline) {
			t.Fatalf("%s: the note does not follow the greeting once:\n%s", c.language, frame)
		}
		m.printing = true
		var state view.State
		turn := p.Turn{ID: "turn", Items: []p.Item{{ID: "a", Turn: "turn", Text: "done", State: p.ItemCompleted}}}
		if err := state.Reset(p.AttachResult{Mode: p.AttachSnapshot, Incarnation: "one", Snapshot: &p.Snapshot{Running: []p.Turn{turn}}}); err != nil {
			t.Fatal(err)
		}
		m.Update(state)
		m.Update(state)
		queued := ansi.Strip(strings.Join(m.printQueue, "\n"))
		if strings.Count(queued, c.note) != 1 || strings.Index(queued, c.note) > strings.Index(queued, "done") {
			t.Fatalf("%s: the note did not go into the history once, before the work: %q", c.language, queued)
		}
		if strings.Contains(ansi.Strip(m.View().Content), c.note) {
			t.Fatalf("%s: the note stayed on screen after it was printed", c.language)
		}
	}
}
