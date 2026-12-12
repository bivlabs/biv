package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
)

const talkFromInstaller = "BIV_SETUP_FROM_INSTALLER"

type setupTalk struct {
	out    io.Writer
	lang   string
	quiet  bool
	colour bool
	asking bool
	spoken bool
}

func newSetupTalk(out io.Writer, lang string, quiet bool) *setupTalk {
	return &setupTalk{out: out, lang: lang, quiet: quiet, colour: talkColour(out, os.Getenv)}
}

func talkColour(out io.Writer, getenv func(string) string) bool {
	f, ok := out.(*os.File)
	return ok && isTerminal(f) && talkColourAllowed(getenv)
}

func talkColourAllowed(getenv func(string) string) bool {
	term := getenv("TERM")
	return getenv("NO_COLOR") == "" && term != "" && term != "dumb"
}

const (
	talkBold  = "\x1b[1m"
	talkDim   = "\x1b[2m"
	talkGreen = "\x1b[32m"
	talkReset = "\x1b[0m"
)

func talkPaint(t *setupTalk, style, text string) string {
	if !t.colour {
		return text
	}
	return style + text + talkReset
}

func talkTitle(t *setupTalk) error {
	if t.quiet {
		return nil
	}
	brand, rest, _ := strings.Cut(setupSay(t.lang, talkTitleLine), " ")
	t.spoken = true
	_, err := fmt.Fprint(t.out, talkPaint(t, talkBold, brand), talkPaint(t, talkDim, " "+rest), "\n",
		talkPaint(t, talkDim, strings.Repeat("─", 32)), "\n")
	return err
}

func talkTell(t *setupTalk, line setupLine, args ...any) error {
	text := setupSay(t.lang, line)
	if len(args) > 0 {
		text = fmt.Sprintf(text, args...)
	}
	return talkTellText(t, line.enter, text)
}

func talkTellText(t *setupTalk, mark setupEnter, text string) error {
	if t.quiet {
		return nil
	}
	if t.asking {
		if _, err := fmt.Fprintln(t.out); err != nil {
			return err
		}
		t.asking = false
	}
	first, subs, _ := strings.Cut(text, "\n")
	switch mark {
	case setupSaysDone:
		first = talkPaint(t, talkGreen, "✓") + " " + first
	case setupSaysStarting:
		first = talkPaint(t, talkDim, "→ "+first)
	default:
		first = talkPaint(t, talkDim, "· "+first)
	}
	t.spoken = true
	if _, err := fmt.Fprint(t.out, "  ", first, "\n"); err != nil {
		return err
	}
	for sub := range strings.SplitSeq(subs, "\n") {
		if sub == "" {
			continue
		}
		if _, err := fmt.Fprint(t.out, "    ", talkPaint(t, talkDim, sub), "\n"); err != nil {
			return err
		}
	}
	return nil
}

func talkQuestions(t *setupTalk) {
	if t.quiet || t.asking {
		return
	}
	if t.spoken {
		fmt.Fprintln(t.out)
	}
	t.asking, t.spoken = true, false
}

func talkAsk(t *setupTalk, in *bufio.Reader, question setupLine) bool {
	talkQuestions(t)
	return setupAsk(t.out, in, t.lang, question)
}

func talkGap(t *setupTalk) error {
	if t.quiet || !t.asking && !t.spoken {
		return nil
	}
	t.asking, t.spoken = false, false
	_, err := fmt.Fprintln(t.out)
	return err
}
