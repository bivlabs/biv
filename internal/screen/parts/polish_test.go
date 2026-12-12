package parts

import (
	"fmt"
	"strings"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestHeaderAndDetailUseAppBarSurface(t *testing.T) {
	f := Frame{Layout: Measure(80, 24), Copy: Words("ko"), Theme: theme.Resolve(colorprofile.TrueColor, true)}
	hdr := f.Header("bookshop", "연결됨", false)
	if len(hdr) != 1 || ansi.StringWidth(hdr[0]) != 80 {
		t.Fatalf("unexpected header dimensions: %q", hdr)
	}
	if !strings.Contains(hdr[0], "48;2;224;182;152") || !strings.Contains(hdr[0], "48;2;33;33;36") {
		t.Errorf("header missing Chip pill or Bar fill: %q", hdr[0])
	}
	detail := strings.Split(f.DetailFrame([]string{"  내용"}, 1, 2, false, ""), "\n")
	if len(detail) != 24 || ansi.StringWidth(detail[0]) != 80 || ansi.StringWidth(detail[23]) != 80 {
		t.Fatalf("unexpected detail frame dimensions: %d rows", len(detail))
	}
	if !strings.Contains(detail[0], "48;2;224;182;152") || !strings.Contains(detail[23], "48;2;33;33;36") {
		t.Errorf("detail frame missing AppBar pill or Bar footer: top=%q bottom=%q", detail[0], detail[23])
	}
}

func TestGateFooterAndUsageBadgesUseSemanticTones(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	reset := now.Add(6 * time.Hour)
	f := Frame{Layout: Measure(80, 24), Copy: Words("ko"), Theme: theme.Resolve(colorprofile.TrueColor, true)}

	ready := f.GateFooter("○ "+f.Copy.Ready, f.Copy.Usage.Close, now)
	if !strings.Contains(ready, "38;2;107;206;156") || ansi.StringWidth(ready) != 80 {
		t.Errorf("ready gate footer missing OK dot color: %q", ready)
	}
	working := f.GateFooter("● "+f.Copy.Working, f.Copy.Usage.Close, now)
	if !strings.Contains(working, "38;2;224;182;152") || ansi.StringWidth(working) != 80 {
		t.Errorf("working gate footer missing Accent dot color: %q", working)
	}

	rows := f.UsageRows([]string{"openai", "anthropic"}, []p.QuotaWindow{
		{Provider: "openai", Window: "five_hour", UsedPercent: 25, ResetsAt: &reset},
		{Provider: "anthropic", Window: "five_hour", UsedPercent: 100, ResetsAt: &reset},
	}, "openai", now)
	if len(rows) < 7 {
		t.Fatalf("expected two plan blocks, got %d rows", len(rows))
	}
	if !strings.Contains(rows[0], "38;2;224;182;152") || !strings.Contains(rows[4], "38;2;235;192;91") {
		t.Errorf("usage plan badges missing Accent/Warn tones: active=%q resting=%q", rows[0], rows[4])
	}
	if !strings.Contains(rows[1], "38;2;184;180;176") {
		t.Errorf("usage window label missing Dim tone: %q", rows[1])
	}
}

func TestActiveControlEscHints(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c, words := Words(lang), QuestionWords(lang)
			if c.StopControl == "" {
				t.Fatalf("Copy.StopControl is empty for %q", lang)
			}
			allowHead, allowEsc, ok := strings.Cut(c.AllowCancel, " · ")
			if !ok || allowEsc == c.StopControl {
				t.Fatalf("unexpected AllowCancel %q for StopControl %q", c.AllowCancel, c.StopControl)
			}
			pickHead, pickEsc, ok := strings.Cut(c.PickSkip, " · ")
			if !ok || pickEsc == c.StopControl {
				t.Fatalf("unexpected PickSkip %q for StopControl %q", c.PickSkip, c.StopControl)
			}
			allowStop := allowHead + " · " + c.StopControl
			pickStop := pickHead + " · " + c.StopControl
			help := "? " + c.Help

			idle := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.TrueColor, true)}
			if got := idle.EscHint(words.Esc(true, 0)); got != "" {
				t.Errorf("inactive required EscHint = %q, want empty", got)
			}
			if got := idle.EscHint(words.Esc(false, 1)); got != words.Delegate {
				t.Errorf("inactive interview EscHint = %q, want %q", got, words.Delegate)
			}
			if got := idle.GateKeys(true); got != c.AllowCancel {
				t.Errorf("inactive GateKeys(true) = %q, want %q", got, c.AllowCancel)
			}
			if got := idle.GateKeys(false); got != c.PickSkip {
				t.Errorf("inactive GateKeys(false) = %q, want %q", got, c.PickSkip)
			}
			if got := ansi.Strip(idle.DetailFrame([]string{"  body"}, 1, 1, false, "")); !strings.Contains(got, c.Detail.Back) {
				t.Errorf("inactive DetailFrame missing %q: %q", c.Detail.Back, got)
			}
			compactIdle := idle
			compactIdle.Layout = Measure(68, 24)
			if got := ansi.Strip(compactIdle.GateFooter("! Approval", compactIdle.GateKeys(true), now)); !strings.Contains(got, help) {
				t.Errorf("inactive compact GateFooter missing %q: %q", help, got)
			}

			active := idle
			active.ControlActive = true
			for _, normal := range []string{"", words.Esc(true, 0), words.Esc(false, 0), words.Esc(false, 1), c.Detail.Back} {
				if got := active.EscHint(normal); got != c.StopControl {
					t.Errorf("active EscHint(%q) = %q, want %q", normal, got, c.StopControl)
				}
			}
			if got := active.GateKeys(true); got != allowStop {
				t.Errorf("active GateKeys(true) = %q, want %q", got, allowStop)
			}
			if got := active.GateKeys(false); got != pickStop {
				t.Errorf("active GateKeys(false) = %q, want %q", got, pickStop)
			}
			if got := ansi.Strip(active.Gate("Share the page?", true)[1]); got != allowStop {
				t.Errorf("active Gate(approval) keys = %q, want %q", got, allowStop)
			}
			if got := ansi.Strip(active.Gate("Which style?", false)[1]); got != pickStop {
				t.Errorf("active Gate(question) keys = %q, want %q", got, pickStop)
			}
			detail := ansi.Strip(active.DetailFrame([]string{"  body"}, 1, 1, false, ""))
			if !strings.Contains(detail, c.StopControl) || strings.Contains(detail, c.Detail.Back) {
				t.Errorf("active DetailFrame should show %q instead of %q: %q", c.StopControl, c.Detail.Back, detail)
			}
			wideFoot := active.GateFooter("! Waiting", active.GateKeys(true), now)
			if ansi.StringWidth(wideFoot) != 80 || !strings.Contains(ansi.Strip(wideFoot), allowStop) {
				t.Errorf("active 80-col GateFooter = %q (width %d), want %q", ansi.Strip(wideFoot), ansi.StringWidth(wideFoot), allowStop)
			}
			compactActive := active
			compactActive.Layout = Measure(68, 24)
			compactFoot := compactActive.GateFooter("! Waiting", compactActive.GateKeys(true), now)
			if ansi.StringWidth(compactFoot) != 68 || !strings.Contains(ansi.Strip(compactFoot), c.StopControl) || strings.Contains(ansi.Strip(compactFoot), help) {
				t.Errorf("active compact GateFooter = %q (width %d), want %q without %q", ansi.Strip(compactFoot), ansi.StringWidth(compactFoot), c.StopControl, help)
			}
		})
	}
}

func TestFolderStopExitReceipt(t *testing.T) {
	clause := func(pair [2]string, n int) string {
		format := pair[0]
		if n != 1 && pair[1] != "" {
			format = pair[1]
		}
		return fmt.Sprintf(format, n)
	}
	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			e := Words(lang).Exit
			if e.Nothing == "" || strings.Contains(e.Nothing, "0") || 4+ansi.StringWidth(e.Nothing) > 80 {
				t.Fatalf("Exit.Nothing invalid for %q: %q", lang, e.Nothing)
			}
			if e.Detached == "" || e.Detached == e.Nothing || 4+ansi.StringWidth(e.Detached) > 80 {
				t.Fatalf("Exit.Detached invalid for %q: %q", lang, e.Detached)
			}
			for _, pair := range [][2]string{e.Stopped, e.Paused, e.Finished} {
				if pair[0] == "" {
					t.Fatalf("empty singular exit format for %q: %#v", lang, e)
				}
				if lang == "en" && (pair[1] == "" || pair[1] == pair[0]) {
					t.Errorf("expected distinct English plural format in %#v", pair)
				}
			}

			for _, counts := range [][3]int{{0, 0, 0}, {-1, 0, 0}} {
				if got := e.Receipt(counts[0], counts[1], counts[2]); got != e.Nothing {
					t.Errorf("Receipt(%v) = %q, want %q", counts, got, e.Nothing)
				}
			}

			for _, tc := range [][3]int{
				{1, 0, 0}, {2, 0, 0},
				{0, 1, 0}, {0, 2, 0},
				{0, 0, 1}, {0, 0, 2},
				{2, 1, 0}, {2, 0, 1}, {0, 1, 1},
				{2, 1, 1}, {12, 10, 10},
			} {
				var wantParts []string
				if tc[0] > 0 {
					wantParts = append(wantParts, clause(e.Stopped, tc[0]))
				}
				if tc[1] > 0 {
					wantParts = append(wantParts, clause(e.Paused, tc[1]))
				}
				if tc[2] > 0 {
					wantParts = append(wantParts, clause(e.Finished, tc[2]))
				}
				want := strings.Join(wantParts, " · ") + "."
				got := e.Receipt(tc[0], tc[1], tc[2])
				if got != want {
					t.Errorf("Receipt(%v) = %q, want %q", tc, got, want)
				}
				if tc[0] == 0 && strings.Contains(got, clause(e.Stopped, 0)) {
					t.Errorf("Receipt(%v) leaked zero stopped clause: %q", tc, got)
				}
				if tc[1] == 0 && strings.Contains(got, clause(e.Paused, 0)) {
					t.Errorf("Receipt(%v) leaked zero paused clause: %q", tc, got)
				}
				if tc[2] == 0 && strings.Contains(got, clause(e.Finished, 0)) {
					t.Errorf("Receipt(%v) leaked zero finished clause: %q", tc, got)
				}
				if w := 4 + ansi.StringWidth(got); w > 80 {
					t.Errorf("Receipt(%v) width %d exceeds 80 cols: %q", tc, w, got)
				}
			}
		})
	}
}

func TestOpenFailedCopy(t *testing.T) {
	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			if c.OpenFailed == "" {
				t.Fatalf("Copy.OpenFailed is empty for %q", lang)
			}
			if c.OpenFailed == c.OpenResult || c.OpenFailed == c.StopFailed {
				t.Errorf("Copy.OpenFailed collides with another label: %q", c.OpenFailed)
			}
			if w := 4 + ansi.StringWidth(c.OpenFailed); w > 80 {
				t.Errorf("Copy.OpenFailed width %d exceeds 80 cols: %q", w, c.OpenFailed)
			}
		})
	}
}

func TestBrowserKeyboardScopeCopy(t *testing.T) {
	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			b := Words(lang).Browser
			if strings.TrimSpace(b.Keyboard) == "" {
				t.Fatalf("Browser.Keyboard is empty for %q", lang)
			}
			if strings.TrimSpace(b.KeyboardMissed) == "" {
				t.Fatalf("Browser.KeyboardMissed is empty for %q", lang)
			}
			if b.KeyboardMissed == b.Keyboard {
				t.Errorf("Browser.KeyboardMissed equals Browser.Keyboard in %q: %q", lang, b.KeyboardMissed)
			}
			for _, label := range []string{b.Keyboard, b.KeyboardMissed} {
				if label == b.Desktop || label == b.Mobile || label == b.Both {
					t.Errorf("keyboard scope label collides with viewport scope in %q: %q", lang, label)
				}
				for _, bad := range []string{"엔진", "에이전트", "주인님", "비브"} {
					if strings.Contains(label, bad) {
						t.Errorf("forbidden term %q in %q keyboard scope label: %q", bad, lang, label)
					}
				}
			}
		})
	}
}
