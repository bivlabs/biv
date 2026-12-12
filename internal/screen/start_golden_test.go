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
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

func TestFolderStartFrames(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	t.Setenv("BIV_THEME", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, scene := range []struct {
		name, dir      string
		files, folders int
		ext            string
	}{
		{"empty", "new-project", 0, 0, ""}, {"web", "my-bookshop", 14, 0, ".html"}, {"photos", "jeju-trip-photos", 48, 0, ".jpg"}, {"docs", "2026-budget", 9, 0, ".csv"}, {"mixed", "Downloads", 0, 3, ""},
	} {
		path := filepath.Join(home, scene.dir)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		for i := range scene.files {
			ext := scene.ext
			if scene.name == "web" && i == 0 {
				ext = ".svg"
			}
			if err := os.WriteFile(filepath.Join(path, fmt.Sprint(i)+ext), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		for i := range scene.folders {
			if err := os.Mkdir(filepath.Join(path, fmt.Sprint(i)), 0700); err != nil {
				t.Fatal(err)
			}
		}
		for _, lang := range []string{"ko", "en"} {
			for _, size := range [][2]int{{64, 24}, {80, 24}, {120, 36}} {
				standardSets := scene.name == "empty" || scene.name == "web"
				if !standardSets && (size[0] == 64 || lang == "en" && (size[0] != 120 || os.Getenv("BIV_SCREEN_ANSI_DIR") == "")) {
					continue
				}
				for _, input := range []string{"", "2"} {
					if input != "" && (scene.name != "web" || lang != "ko" || size[0] == 64) {
						continue
					}
					name := "start-" + scene.name
					if input != "" {
						name += "-selected-" + input
					}
					name += fmt.Sprintf("-%s-%dx%d", lang, size[0], size[1])
					t.Run(name, func(t *testing.T) {
						now := time.Unix(3600, 0).UTC()
						m := New(Options{Workspace: path, Language: lang, Clock: func() time.Time { return now }}, nil)
						m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
						m.Update(view.State{Auth: []p.AuthState{{Provider: "openai", State: p.SignedIn}, {Provider: "anthropic", State: p.SignedIn}}, Quota: []p.QuotaWindow{{Provider: "openai", UsedPercent: 7}, {Provider: "anthropic", UsedPercent: 19}}})
						if input != "" {
							m.Update(tea.KeyPressMsg{Text: input, Code: '2'})
						}
						plain := ansi.Strip(m.View().Content)
						rows := strings.Split(plain, "\n")
						if len(rows) != size[1] {
							t.Fatalf("height %d", len(rows))
						}
						for i, row := range rows {
							if ansi.StringWidth(row) > size[0] {
								t.Fatalf("row %d overflows: %q", i, row)
							}
						}
						if standardSets || lang == "ko" {
							checkGolden(t, name, plain)
						}
						writeDesignerFrame(t, name, m, plain)
					})
				}
			}
		}
	}
}
