package screen

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

func dockText(frame string) []string {
	rows := strings.Split(frame, "\n")
	var body []string
	for _, row := range rows {
		if strings.HasPrefix(row, "  ╭") {
			body = nil
		}
		if strings.HasPrefix(row, "  │ ") && strings.HasSuffix(row, " │") {
			body = append(body, strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(row, "  │ "), " │")))
		}
	}
	return body
}

func TestDockCursorAndHint(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("BIV_SCREEN", "full")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, sz := range [][2]int{{80, 24}, {120, 36}} {
		m := New(Options{Workspace: dir, DraftDir: t.TempDir()}, nil)
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		check := func(x, y int, hint string) {
			t.Helper()
			v := m.View()
			if v.Cursor == nil || v.Cursor.X != x || v.Cursor.Y != y {
				t.Fatalf("%v: cursor %+v, want %d,%d", sz, v.Cursor, x, y)
			}
			row := strings.Split(ansi.Strip(v.Content), "\n")[y]
			if hint != "" && !strings.HasSuffix(strings.TrimSuffix(row, " │"), hint) {
				t.Fatalf("%v: wrong hint: %q", sz, row)
			}
		}
		y := sz[1] - 3
		check(6, y, "["+m.frame.Copy.SendHint+"]")
		m.input.insert("2")
		check(7, y, "["+m.frame.Copy.StartHint+"]")
		m.input.insert("가\n끝")
		m.input.edit("home")
		m.input.edit("left")
		check(9, y-1, "")
		m.images = []attachment{{data: []byte{1}}}
		check(9, y-1, "")
		if !strings.Contains(dockText(ansi.Strip(m.View().Content))[0], "[image-1.png") {
			t.Fatal("attachment lost its dock row")
		}
		m.input = editor{}
		m.Update(view.State{ActiveTurns: map[p.TurnID]p.Turn{"t": {ID: "t"}}})
		check(6, y, "Esc "+m.frame.Copy.Footer.Stop)
		m.input.insert(strings.Repeat("x", sz[0]-12))
		check(sz[0]-6, y, "")
		row := strings.Split(ansi.Strip(m.View().Content), "\n")[y]
		if strings.Contains(row, "Esc") || strings.Contains(row, "Enter") {
			t.Fatal("hint displaced typed text")
		}
	}
}

func TestFooterMeterBudget(t *testing.T) {
	now := time.Unix(3600, 0)
	for _, tc := range []struct {
		width, used int
		warning     string
		bars        bool
	}{
		{120, 19, "", true}, {104, 19, "", true}, {100, 19, "", false}, {120, 80, "", false}, {120, 81, "", false}, {120, 19, "!", false},
	} {
		f := parts.Frame{Layout: parts.Measure(tc.width, 36), Copy: parts.Words("en"), AccountWarning: tc.warning,
			Readings: []parts.Reading{{Provider: "openai", Windows: []p.QuotaWindow{{UsedPercent: 7}}}, {Provider: "anthropic", Windows: []p.QuotaWindow{{UsedPercent: float64(tc.used)}}}}}
		row := ansi.Strip(f.Footer("", false, nil, now))
		if strings.Contains(row, "█") != tc.bars || ansi.StringWidth(row) != tc.width {
			t.Fatalf("%+v: %q", tc, row)
		}
		if tc.bars && (!strings.Contains(row, "████░ 93%") || !strings.Contains(row, fmt.Sprintf("████░ %d%%", 100-tc.used)) || !strings.Contains(row, "/limits")) {
			t.Fatalf("incomplete healthy footer: %q", row)
		}
	}
}
