package screen

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func checkGolden(t *testing.T, name, frame string) {
	t.Helper()
	if os.Getenv("BIV_SCREEN_GOLDEN_UPDATE") == "1" {
		if err := os.WriteFile(filepath.Join("testdata", name+".golden"), []byte(frame+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join("testdata", name+".golden"))
	if err != nil {
		t.Errorf("%s: %v", name, err)
	}
	if frame+"\n" != string(data) {
		t.Errorf("FRAME %s %q", name, frame)
	}
}

func TestEmptyFrame(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("REDUCED_MOTION", "")
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_THEME", "dark")
	t.Setenv("NO_COLOR", "1")
	dir := filepath.Join(t.TempDir(), "my-bookshop")
	synctest.Test(t, func(t *testing.T) {
		for _, lang := range []string{"en", "ko"} {
			for _, size := range [][2]int{{80, 24}, {120, 36}, {68, 24}, {52, 12}} {
				w, h := size[0], size[1]
				m := New(Options{Workspace: dir, Language: lang, RedirectedFromHome: w == 80}, nil)
				title := "Connected"
				if lang == "ko" {
					title = "연결됨"
				}
				m.Update(view.State{Auth: []p.AuthState{{State: p.SignedIn, Display: p.Display{Title: title}}}})
				m.Update(tea.WindowSizeMsg{Width: w, Height: h})
				v := m.View()
				plain := ansi.Strip(v.Content)
				rows := strings.Split(plain, "\n")
				if !v.AltScreen || (w >= 60 && len(rows) != h) || (w < 60 && len(rows) != 1) {
					t.Fatalf("unexpected full frame at %dx%d: %d rows", w, h, len(rows))
				}
				for _, row := range rows {
					if n := ansi.StringWidth(row); n > w {
						t.Errorf("%d cells exceed %d: %q", n, w, row)
					}
				}
				checkGolden(t, fmt.Sprintf("empty-%s-%dx%d", lang, w, h), plain)
			}
		}
	})
}

func TestStyledEmptyFrame(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("REDUCED_MOTION", "")
	t.Setenv("BIV_SCREEN", "")
	dir := filepath.Join(t.TempDir(), "my-bookshop")
	for _, mode := range []string{"light", "dark", "256", "no-color"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("NO_COLOR", "")
			t.Setenv("BIV_THEME", "light")
			profile := colorprofile.TrueColor
			switch mode {
			case "dark":
				t.Setenv("BIV_THEME", "dark")
			case "256":
				profile = colorprofile.ANSI256
			case "no-color":
				t.Setenv("NO_COLOR", "1")
			}
			synctest.Test(t, func(t *testing.T) {
				m := New(Options{Workspace: dir, Language: "ko", RedirectedFromHome: true}, nil)
				m.Update(tea.ColorProfileMsg{Profile: profile})
				m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
				v := m.View()
				if v.AltScreen || strings.Count(v.Content, "\n") >= 23 || m.frame.Theme.Motion {
					t.Fatal("expected a static inline live region, not a full viewport")
				}
				checkGolden(t, "styled-"+mode, v.Content)
			})
		})
	}
}
