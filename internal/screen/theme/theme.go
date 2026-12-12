package theme

import (
	"image/color"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

type Theme struct {
	Accent, Ink, Dim, Faint, Band, Bar          lipgloss.Style
	Info, Tool, OK, Warn, Bad                   lipgloss.Style
	Border, Sel, Hit, Chip, MarkDot, MarkShadow lipgloss.Style
	MarkRamp                                    [9]lipgloss.Style
	colored                                     bool
	Motion                                      bool
}

func Resolve(profile colorprofile.Profile, dark bool) Theme {
	motion := os.Getenv("BIV_MOTION") != "off" && os.Getenv("REDUCED_MOTION") != "1"
	if os.Getenv("NO_COLOR") != "" || profile <= colorprofile.ASCII {
		dim := lipgloss.NewStyle().Faint(true)
		bold := lipgloss.NewStyle().Bold(true)
		t := Theme{Dim: dim, Faint: dim, MarkShadow: dim, MarkDot: bold, Chip: bold}
		for i := range t.MarkRamp {
			t.MarkRamp[i] = bold
		}
		return t
	}
	switch os.Getenv("BIV_THEME") {
	case "light":
		dark = false
	case "dark":
		dark = true
	}
	p := LightPalette
	if dark {
		p = DarkPalette
	}
	colour := func(c Color) color.Color {
		if profile == colorprofile.TrueColor {
			return lipgloss.Color(c.Hex)
		}
		return profile.Convert(ansi.IndexedColor(c.Xterm256))
	}
	fg := func(c Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(colour(c)) }
	t := Theme{
		colored: true, Border: fg(p.Border), Sel: fg(p.Ink).Background(colour(p.Sel)),
		Hit: fg(p.HitFg).Background(colour(p.HitBg)), Chip: fg(p.ChipFg).Background(colour(p.ChipBg)).Bold(true),
		MarkDot: fg(p.MarkDot).Bold(true), MarkShadow: fg(p.MarkShadow).Faint(true),
		Accent: fg(p.Accent), Ink: fg(p.Ink), Dim: fg(p.Dim), Faint: fg(p.Faint),
		Band: fg(p.Ink).Background(colour(p.Band)), Bar: fg(p.Dim).Background(colour(p.Bar)),
		Info: fg(p.Info), Tool: fg(p.Tool), OK: fg(p.OK), Warn: fg(p.Warn), Bad: fg(p.Bad), Motion: motion,
	}
	for i, c := range p.MarkRamp {
		t.MarkRamp[i] = fg(c).Bold(true)
	}
	return t
}

func (t Theme) Pill(text string, primary bool) string {
	style := t.Hit
	if primary {
		style = t.Chip
	}
	if !t.colored {
		return style.Render("[" + text + "]")
	}
	return style.Render(" " + text + " ")
}

func (t Theme) Link(url, text string) string {
	if !t.colored {
		return text
	}
	return ansi.SetHyperlink(url) + text + ansi.ResetHyperlink()
}

func (t Theme) Style(class string) lipgloss.Style {
	s := t.Ink
	var bold, italic, strike, underline bool
	for _, word := range strings.Fields(class) {
		switch word {
		case "acc", "accent":
			s = t.Accent
		case "sea", "info":
			s = t.Info
		case "sand", "warn":
			s = t.Warn
		case "tool":
			s = t.Tool
		case "ok":
			s = t.OK
		case "bad":
			s = t.Bad
		case "dim":
			s = t.Dim
		case "faint":
			s = t.Faint
		case "b":
			bold = true
		case "i":
			italic = true
		case "s":
			strike = true
		case "pre":
			underline = true
		}
	}
	return s.Bold(bold).Italic(italic).Strikethrough(strike).Underline(underline)
}
