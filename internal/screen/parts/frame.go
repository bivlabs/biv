package parts

import (
	"fmt"
	"github.com/bivlabs/biv/internal/screen/folder"
	"path/filepath"
	"strings"

	"charm.land/lipgloss/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/x/ansi"
)

func (f Frame) FocusLine(d p.Display, position int) string {
	return f.Theme.Accent.Render(fit(fmt.Sprintf("› %s %d · %s", f.Copy.Detail.Item, position, BoundDisplay(d, f.Width).Title), f.Width))
}

type Frame struct {
	Layout
	Theme theme.Theme
	Copy  Copy
	Full  bool
	Spin  int

	Folder        folder.Facts
	Readings      []Reading
	Started       bool
	ControlActive bool
	Planning      bool
	NotKept       bool

	AccountWarning string
}

func (f Frame) EscHint(normal string) string {
	if f.ControlActive && f.Copy.StopControl != "" {
		return f.Copy.StopControl
	}
	return normal
}

func (f Frame) GateKeys(approval bool) string {
	keys := f.Copy.PickSkip
	if approval {
		keys = f.Copy.AllowCancel
	}
	if !f.ControlActive || f.Copy.StopControl == "" {
		return keys
	}
	if before, _, ok := strings.Cut(keys, " · "); ok {
		return before + " · " + f.Copy.StopControl
	}
	return f.Copy.StopControl
}

func (f Frame) folder(path string, redirected bool) string {
	if redirected {
		return "~/Biv"
	}
	if path == "" {
		return ""
	}
	name := oneLine(filepath.Base(path))
	if f.Size == Compact && filepath.Dir(path) != "." {
		name = "…/" + name
	}
	return suffix(name, f.Width/2)
}

func (f Frame) bar(style lipgloss.Style) lipgloss.Style {
	if f.Full {
		return style.Inherit(f.Theme.Bar)
	}
	return style
}

func (f Frame) split(left, right string) string {
	gap := f.Width - ansi.StringWidth(left) - ansi.StringWidth(right)
	if right == "" && !f.Full {
		return left
	}
	return left + f.bar(lipgloss.NewStyle()).Render(strings.Repeat(" ", max(0, gap))) + right
}

func (f Frame) spread(left, right string) string {
	if right == "" && !f.Full {
		return left
	}
	return left + strings.Repeat(" ", max(0, f.Width-ansi.StringWidth(left)-ansi.StringWidth(right))) + right
}

func (f Frame) Header(path, title string, redirected bool) []string {
	t := f.Theme
	f.Full = true
	left := t.Pill(brand, true)
	if folder := f.folder(path, redirected); folder != "" {
		left += f.bar(t.Ink.Bold(true)).Render(" " + folder)
	}
	right := suffix(oneLine(title), max(0, f.Width-ansi.StringWidth(left)-1))
	if right != "" {
		right = f.bar(t.Dim).Render(right)
	}
	return f.headerRows(f.split(left, right), redirected)
}

func (f Frame) AppHeader(path, title, connected string, redirected bool) []string {
	t := f.Theme
	f.Full = true
	left := t.Pill(brand, true) + f.bar(t.Ink.Bold(true)).Render(" "+f.folder(path, redirected))
	right := ""
	if connected != "" {
		right = f.bar(t.OK).Render("● " + connected + " ")
		if oneLine(title) != "" {
			right = f.bar(t.Faint).Render("  ·  ") + right
		}
	}
	title = suffix(oneLine(title), f.Width-ansi.StringWidth(left+right)-1)
	return f.headerRows(f.split(left, f.bar(t.Dim).Render(title)+right), redirected)
}

func (f Frame) headerRows(line string, redirected bool) []string {
	t := f.Theme
	rows := []string{line}
	if redirected {
		rows = append(rows, "  "+t.Info.Render("· ")+t.Dim.Render(f.Copy.Safe), "    "+t.Dim.Render(f.Copy.SafeNext))
	}
	return rows
}

func (f Frame) Gate(title string, approval bool) []string {
	prefix, style := f.Copy.Question, f.Theme.Accent
	if approval {
		prefix, style = f.Copy.Approval, f.Theme.Warn
	}
	return []string{style.Bold(true).Render(fit(prefix+oneLine(title), f.Width)), f.Theme.Dim.Render(fit(f.GateKeys(approval), f.Width))}
}

func (f Frame) TinyNotice() string {
	msg := f.Copy.Widen
	if ansi.StringWidth(msg) > f.Width {
		msg = f.Copy.WidenShort
	}
	return f.Theme.Dim.Render(fit(msg, f.Width))
}
