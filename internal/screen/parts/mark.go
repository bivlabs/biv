package parts

import "strings"

var markGlyphs = [...]string{
	"▄███████████▄▄        ▄▄                      ",
	"██████▀▀▀▀▀████▄     ████░                    ",
	"█████░░     ████░░    ▀▀░░░                   ",
	"██████▄▄▄▄▄███▀░░░    ▄▄░░   ▄▄          ▄▄   ",
	"██████▀▀▀▀▀█████▄    ████░   ████      ████░░ ",
	"█████░░     ▀████▄░  ████░░   ████░   ████░░░ ",
	"█████░░     ▄████▀░░ ████░░    ████░ ████░░░  ",
	"███████▄▄▄▄█████▀░░░ ████░░     ████████░░░   ",
	"▀████████████▀▀░░░░  ▀██▀░░      ▀████▀░░░    ",
	"  ░░░░░░░░░░░░░░░      ░░░░        ░░░░░░     ",
}

var markMask = [...]string{
	"LLLLLLLLLLLLLL........DD......................",
	"LLLLLLLLLLLLLLLL.....DDDDS....................",
	"LLLLLSS.....LLLLSS....DDSSS...................",
	"LLLLLLLLLLLLLLLSSS....LLSS...LL..........LL...",
	"LLLLLLLLLLLLLLLLL....LLLLS...LLLL......LLLLSS.",
	"LLLLLSS.....LLLLLLS..LLLLSS...LLLLS...LLLLSSS.",
	"LLLLLSS.....LLLLLLSS.LLLLSS....LLLLS.LLLLSSS..",
	"LLLLLLLLLLLLLLLLLSSS.LLLLSS.....LLLLLLLLSSS...",
	"LLLLLLLLLLLLLLLSSSS..LLLLSS......LLLLLLSSS....",
	"..SSSSSSSSSSSSSSS......SSSS........SSSSSS.....",
}

func (f Frame) mark() []string {
	rows := make([]string, len(markGlyphs))
	for i, line := range markGlyphs {
		glyphs, mask := []rune(line), markMask[i]
		var b strings.Builder
		for start := 0; start < len(mask); {
			end := start + 1
			for end < len(mask) && mask[end] == mask[start] {
				end++
			}
			run := string(glyphs[start:end])
			switch mask[start] {
			case 'L':
				run = f.Theme.MarkRamp[i].Render(run)
			case 'D':
				run = f.Theme.MarkDot.Render(run)
			case 'S':
				run = f.Theme.MarkShadow.Render(run)
			}
			b.WriteString(run)
			start = end
		}
		rows[i] = b.String()
	}
	return rows
}
