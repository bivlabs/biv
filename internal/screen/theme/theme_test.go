package theme

import (
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestVendoredPalette(t *testing.T) {
	data, err := os.ReadFile("palette.go")
	if err != nil {
		t.Fatal(err)
	}
	record, err := os.ReadFile("palette.sha256")
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("%x  palette.go\n", sha256.Sum256(data)); string(record) != want {
		t.Fatalf("vendored palette does not match source record: want %s", want)
	}
}

func TestThemePreferences(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("BIV_THEME", "light")
	t.Setenv("BIV_MOTION", "")
	t.Setenv("REDUCED_MOTION", "")
	light := Resolve(colorprofile.ANSI256, true)
	if !light.Motion || !strings.Contains(light.Tool.Render("tool"), "38;5;30m") {
		t.Fatal("light theme should use the designer's teal index")
	}
	t.Setenv("REDUCED_MOTION", "1")
	if Resolve(colorprofile.TrueColor, true).Motion {
		t.Fatal("reduced motion ignored")
	}
	t.Setenv("NO_COLOR", "1")
	mono := Resolve(colorprofile.TrueColor, true)
	if mono.Motion || mono.Tool.Render("tool") != "tool" || !mono.Style("dim b i pre s").GetFaint() {
		t.Fatal("monochrome should preserve emphasis but not colour or motion")
	}
}

func TestPillAndMonochromeStyles(t *testing.T) {
	for _, tc := range []struct {
		profile colorprofile.Profile
		no      string
	}{{colorprofile.ASCII, ""}, {colorprofile.TrueColor, "1"}, {colorprofile.ANSI256, ""}} {
		t.Setenv("NO_COLOR", tc.no)
		th := Resolve(tc.profile, true)
		mono := tc.no != "" || tc.profile == colorprofile.ASCII
		for _, primary := range []bool{true, false} {
			p := th.Pill("name", primary)
			want := " name "
			if mono {
				want = "[name]"
			}
			if ansi.Strip(p) != want || strings.Contains(p, "48;5;") == mono {
				t.Errorf("pill %q", p)
			}
		}
		if mono {
			if !th.Chip.GetBold() || !th.MarkDot.GetBold() || !th.MarkShadow.GetFaint() {
				t.Fatal("missing monochrome emphasis")
			}
			styles := []lipgloss.Style{th.Accent, th.Ink, th.Dim, th.Faint, th.Band, th.Bar, th.Info, th.Tool, th.OK, th.Warn, th.Bad, th.Border, th.Sel, th.Hit, th.Chip, th.MarkDot, th.MarkShadow}
			for _, r := range th.MarkRamp {
				if !r.GetBold() {
					t.Fatal("missing mark weight")
				}
				styles = append(styles, r)
			}
			for _, style := range styles {
				if style.GetBackground() != lipgloss.NewStyle().GetBackground() {
					t.Fatal("background set without color")
				}
			}
		}
	}
}
