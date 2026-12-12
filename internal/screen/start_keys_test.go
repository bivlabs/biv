package screen

import (
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/bivlabs/biv/internal/screen/folder"
)

func TestStarterKeys(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	for _, tc := range []struct {
		input  string
		folder string
		key    rune
		card   int
	}{
		{"3", "web", tea.KeyEnter, 3}, {"3월", "web", tea.KeyEnter, 0}, {" 2 ", "web", tea.KeyTab, 2}, {"1", "empty", tea.KeyEnter, 0}, {"1", "missing", tea.KeyEnter, 0}, {"2", "started", tea.KeyEnter, 0},
	} {
		t.Run(tc.folder+tc.input, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "index.html")
			if tc.folder == "missing" {
				dir = filepath.Join(dir, "missing")
			} else if tc.folder != "empty" {
				if err := os.WriteFile(path, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			m := New(Options{Workspace: dir, Thread: "one", Language: "ko", DraftDir: t.TempDir()}, nil)
			c := &composerPeer{}
			m.peer = c
			if tc.folder == "started" {
				m.headerPrinted = true
			}
			m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
			if tc.folder == "web" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			for _, r := range tc.input {
				m.Update(tea.KeyPressMsg{Text: string(r), Code: r})
			}
			if m.input.text != tc.input {
				t.Fatal("digit expanded before confirmation")
			}
			want := tc.input
			if tc.card > 0 {
				want = m.frame.Copy.Start.Cards[folder.Web][tc.card-1].Prompt
			}
			cmd := press(m, tc.key, false)
			if tc.key == tea.KeyTab {
				if cmd != nil || len(c.start) != 0 || m.sending || m.input != (editor{text: want, pos: len(want)}) {
					t.Fatalf("Tab: draft %+v, sending %v", m.input, m.sending)
				}
				return
			}
			if cmd == nil {
				t.Fatal("no submission")
			}
			m.Update(cmd())
			if len(c.start) != 1 || c.start[0].Text != want {
				t.Fatalf("start %+v, want %q", c.start, want)
			}
		})
	}
}
