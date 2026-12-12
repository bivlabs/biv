package parts

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/x/ansi"
)

type MovedConversation struct {
	Title     string
	OldFolder string
}

type MovedFolderState struct {
	Conversations []MovedConversation
	More          int
}

const maxMovedFolderTitles = 3

func MovedFolderNote(f Frame, s MovedFolderState) []string {
	if len(s.Conversations) == 0 {
		return nil
	}
	shown := s.Conversations[:min(len(s.Conversations), maxMovedFolderTitles)]
	more := max(0, s.More) + (len(s.Conversations) - len(shown))
	total := len(shown) + more

	c, t := f.Copy.MovedFolder, f.Theme
	if f.Size == Tiny {
		return movedFolderTiny(f, total)
	}

	w := min(f.Prose, max(12, f.Width-2))
	inner := max(10, w-4)

	heading := movedFolderHeading(c, shown, total, inner)
	rows := []string{"  " + t.Info.Render("· ") + t.Dim.Render(fitTrim(heading, inner))}

	titles := make([]string, 0, len(shown))
	for _, conv := range shown {
		title := oneLine(conv.Title)
		if title == "" {
			title = c.Untitled
		}
		titles = append(titles, title)
	}
	moreText := ""
	if more > 0 {
		moreText = formatCount(c.More, more)
	}
	for _, line := range packMovedTitles(titles, moreText, inner, t) {
		rows = append(rows, "    "+line)
	}
	rows = append(rows, "    "+t.Faint.Render(fitTrim(c.ContinueHint, inner)))
	return rows
}

func MovedFolderRowLine(f Frame, oldFolder string) string {
	if f.Size == Tiny || f.Block < 16 {
		return ""
	}
	short, _ := shortenHomePath(oldFolder)
	if short == "" {
		return ""
	}
	c, t := f.Copy.MovedFolder, f.Theme
	w := f.Block - 4
	label := c.RowLabel + " "
	prefixW := 6 + ansi.StringWidth(label)
	avail := w - prefixW
	if avail < 6 {
		return ""
	}
	pathText := fitTailPath(short, avail)
	arrow := t.Info.Inherit(t.Band).Render("↳ ")
	prefix := t.Faint.Inherit(t.Band).Render(label)
	pathStyled := t.Dim.Inherit(t.Band).Render(pathText)
	return "    " + arrow + prefix + pathStyled
}

func movedFolderHeading(c MovedFolderLabels, shown []MovedConversation, total, inner int) string {
	var folders []string
	for _, conv := range shown {
		if p, _ := shortenHomePath(conv.OldFolder); p != "" && !slices.Contains(folders, p) {
			folders = append(folders, p)
		}
	}
	if len(folders) != 1 {
		return c.HeadingFallback
	}
	tmpl := c.HeadingMany
	if total == 1 {
		tmpl = c.HeadingOne
	}
	fixedW := ansi.StringWidth(fmt.Sprintf(tmpl, ""))
	pathAvail := inner - fixedW
	if pathAvail < 8 {
		return c.HeadingFallback
	}
	return fmt.Sprintf(tmpl, fitTailPath(folders[0], pathAvail))
}

func packMovedTitles(titles []string, moreText string, inner int, t theme.Theme) []string {
	sep := t.Faint.Render(" · ")
	renderLine := func(items []string, tail string) string {
		var b strings.Builder
		for i, item := range items {
			if i > 0 {
				b.WriteString(sep)
			}
			b.WriteString(t.Ink.Render(item))
		}
		if tail != "" {
			if len(items) > 0 {
				b.WriteString(sep)
			}
			b.WriteString(t.Faint.Render(tail))
		}
		return b.String()
	}
	plainWidth := func(items []string, tail string) int {
		w := 0
		for i, item := range items {
			if i > 0 {
				w += 3
			}
			w += ansi.StringWidth(item)
		}
		if tail != "" {
			if len(items) > 0 {
				w += 3
			}
			w += ansi.StringWidth(tail)
		}
		return w
	}

	if plainWidth(titles, moreText) <= inner {
		return []string{renderLine(titles, moreText)}
	}
	if len(titles) == 1 {
		avail := inner
		if moreText != "" {
			avail = max(6, inner-3-ansi.StringWidth(moreText))
		}
		return []string{renderLine([]string{fitTrim(titles[0], avail)}, moreText)}
	}

	split := 1
	for split < len(titles) && plainWidth(titles[:split+1], "") <= inner {
		split++
	}
	if split == len(titles) && moreText != "" {
		split = len(titles) - 1
	}

	line1Items := slices.Clone(titles[:split])
	if plainWidth(line1Items, "") > inner {
		line1Items[0] = fitTrim(line1Items[0], inner)
	}
	line2Items := slices.Clone(titles[split:])
	if plainWidth(line2Items, moreText) > inner {
		tailW := 0
		if moreText != "" {
			tailW = 3 + ansi.StringWidth(moreText)
		}
		var kept []string
		used := 0
		for _, item := range line2Items {
			need := ansi.StringWidth(item)
			if len(kept) > 0 {
				need += 3
			}
			if used+need+tailW <= inner {
				kept = append(kept, item)
				used += need
			} else {
				rem := inner - used - tailW
				if len(kept) > 0 {
					rem -= 3
				}
				if rem >= 8 {
					kept = append(kept, fitTrim(item, rem))
				}
				break
			}
		}
		line2Items = kept
	}

	rows := []string{renderLine(line1Items, "")}
	if len(line2Items) > 0 || moreText != "" {
		rows = append(rows, renderLine(line2Items, moreText))
	}
	return rows
}

func movedFolderTiny(f Frame, total int) []string {
	c, t := f.Copy.MovedFolder, f.Theme
	inner := max(1, f.Width-2)
	row1 := t.Info.Render("· ") + t.Dim.Render(fitTrim(formatCount(c.TinySummary, total), inner))
	row2 := "  " + t.Faint.Render(fitTrim(c.ContinueHint, inner))
	return []string{row1, row2}
}

func shortenHomePath(raw string) (short string, inHome bool) {
	clean := oneLine(raw)
	if clean == "" {
		return "", false
	}
	clean = filepath.Clean(clean)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		home = filepath.Clean(home)
		sep := string(filepath.Separator)
		if clean == home {
			return "~", true
		}
		if strings.HasPrefix(clean, home+sep) {
			return "~" + clean[len(home):], true
		}
	}
	return clean, false
}

func fitTailPath(path string, width int) string {
	if ansi.StringWidth(path) <= width {
		return path
	}
	tail := suffix(path, width)
	rest := strings.TrimPrefix(tail, "…")
	if idx := strings.IndexByte(rest, '/'); idx > 0 && idx < len(rest)-1 {
		return "…" + rest[idx:]
	}
	return tail
}
