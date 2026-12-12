package screen

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestCommandFrames(t *testing.T) {
	for _, lang := range []string{"ko", "en"} {
		for _, size := range [][2]int{{80, 24}, {120, 36}, {68, 24}, {52, 12}} {
			var frames []string
			for _, scene := range []string{"completion", "help", "language", "approval", "question"} {
				m, _, _, s := gateFixture(t, lang)
				switch scene {
				case "completion":
					typeKeys(m, "/")
				case "help":
					typeKeys(m, "?")
				case "language":
					typeKeys(m, "/language")
					press(m, tea.KeyEnter, false)
				case "approval":
					m.Update(s)
				case "question":
					s.Approvals, s.Order = nil, s.Order[1:]
					m.Update(s)
				}
				m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				frame := ansi.Strip(m.View().Content)
				if scene == "help" && m.help {
					writeDesignerFrame(t, fmt.Sprintf("help-%s-%dx%d", lang, size[0], size[1]), m, frame)
				}
				rows := strings.Split(frame, "\n")
				want := size[1]
				if size[0] < 60 {
					want = 1
					if scene == "approval" || scene == "question" {
						want = 2
					}
				}
				if len(rows) != want {
					t.Fatalf("%s %v: height %d", scene, size, len(rows))
				}
				for _, row := range rows {
					if ansi.StringWidth(row) > size[0] {
						t.Fatalf("%s %v: row overflows: %q", scene, size, row)
					}
				}
				frames = append(frames, "== "+scene+" ==", frame)
			}
			checkGolden(t, fmt.Sprintf("commands-%s-%dx%d", lang, size[0], size[1]), strings.Join(frames, "\n"))
		}
	}
}

func TestHelpColorModes(t *testing.T) {
	for _, mode := range []string{"light", "dark", "256", "no-color"} {
		m, _, _, _ := gateFixture(t, "ko")
		t.Setenv("BIV_THEME", mode)
		t.Setenv("NO_COLOR", "")
		profile := colorprofile.TrueColor
		switch mode {
		case "256":
			profile = colorprofile.ANSI256
		case "no-color":
			t.Setenv("NO_COLOR", "1")
		}
		m.Update(tea.ColorProfileMsg{Profile: profile})
		typeKeys(m, "?")
		checkGolden(t, "help-styled-"+mode, m.View().Content)
	}
}
