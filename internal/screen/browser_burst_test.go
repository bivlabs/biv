package screen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

func checkTrial(t *testing.T, lang string) []p.Item {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "core", "protocol", "testdata", "flows", "loop-checks-"+lang+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var result []p.Item
	for l := range bytes.Lines(raw) {
		var row struct{ Msg p.Message }
		if err := json.Unmarshal(l, &row); err != nil {
			t.Fatal(err)
		}
		if row.Msg.Method != "item/completed" {
			continue
		}
		var ch p.ItemChanged
		if err := json.Unmarshal(row.Msg.Params, &ch); err != nil {
			t.Fatal(err)
		}
		result = append(result, ch.Item)
	}
	if len(result) != 16 {
		t.Fatalf("trial items = %d", len(result))
	}
	return result
}

func checkTurn(active bool, rows []p.Item) view.State {
	s := detailState(rows...)
	if active {
		id := rows[0].Turn
		s.ActiveTurns = map[p.TurnID]p.Turn{id: {ID: id, State: p.TurnRunning}}
	}
	return s
}

func TestBrowserBurstHistoryAndDetails(t *testing.T) {
	t.Setenv("BIV_SCREEN", "")
	rows := checkTrial(t, "en")
	m := New(Options{Workspace: t.TempDir()}, nil)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.printing, m.headerPrinted = true, true
	for n := 1; n <= 12; n++ {
		m.Update(checkTurn(true, rows[:n]))
		if len(m.printQueue) != 0 || !slices.Equal(m.visible(), []p.ItemID{rows[0].ID}) {
			t.Fatalf("prefix %d: history=%q focus=%v", n, m.printQueue, m.visible())
		}
	}
	m.Update(checkTurn(true, rows[:13]))
	if len(m.printQueue) != 1 {
		t.Fatalf("closed first burst: %q", m.printQueue)
	}
	first := m.printQueue[0]
	m.Update(checkTurn(false, rows))
	queue := slices.Clone(m.printQueue)
	m.Update(checkTurn(false, slices.Clone(rows)))
	if len(queue) != 3 || queue[0] != first || !slices.Equal(m.printQueue, queue) || len(m.printed) != len(rows) || !slices.Equal(m.visible(), []p.ItemID{rows[0].ID, rows[12].ID, rows[13].ID}) {
		t.Fatalf("history %v; focus %v", m.printQueue, m.visible())
	}
	for _, span := range [][]p.Item{rows[:12], rows[13:]} {
		m.focus = span[0].ID
		press(m, 'o', true)
		if m.detail == nil {
			t.Fatal("Ctrl+O did not open")
		}
		var want []string
		for k, i := range span {
			if k > 0 {
				want = append(want, "")
			}
			render := items.Detail
			if k > 0 {
				render = items.CheckStep
			}
			want = append(want, render(i, m.frame)...)
		}
		if !slices.Equal(m.detail.rows, want) {
			t.Fatalf("detail lost an ordered member: %v", m.detail.rows)
		}
		press(m, 'o', true)
	}
}

func TestBrowserBurstWaitsForOutstandingResult(t *testing.T) {
	t.Setenv("BIV_SCREEN", "")
	rows := checkTrial(t, "en")
	console := rows[11]
	pending := console
	pending.Detail = new(*console.Detail)
	pending.Detail.Check = new(*console.Detail.Check)
	pending.Detail.Check.Errors = nil
	pending.State = p.ItemRunning
	m := New(Options{Workspace: t.TempDir()}, nil)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.printing, m.headerPrinted = true, true
	m.Update(checkTurn(true, []p.Item{rows[0], pending, rows[12]}))
	if len(m.printQueue) != 0 {
		t.Fatalf("printed before console settled: %v", m.printQueue)
	}
	m.Update(checkTurn(false, []p.Item{rows[0], console, rows[12]}))
	if len(m.printQueue) != 2 || !strings.HasPrefix(strings.TrimSpace(ansi.Strip(m.printQueue[0])), "!") {
		t.Fatalf("late console outcome missing: %v", m.printQueue)
	}
}

func TestBrowserBurstBoundaries(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	rows := checkTrial(t, "en")[:5]
	rows[1].Kind = p.ItemThinking
	rows[3].State = p.ItemFailed
	rows[4].Turn = "next"
	m := New(Options{Workspace: t.TempDir()}, nil)
	m.Update(tea.WindowSizeMsg{Width: 68, Height: 24})
	m.Update(checkTurn(true, rows))
	if !slices.Equal(m.visible(), []p.ItemID{rows[0].ID, rows[3].ID, rows[4].ID}) || len(runs(m).bursts[rows[0].ID]) != 2 {
		t.Fatalf("hidden/failed boundaries: %v", m.visible())
	}
	rows[3].State = p.ItemCompleted
	m.Update(checkTurn(true, rows))
	if !slices.Equal(m.visible(), []p.ItemID{rows[0].ID, rows[4].ID}) {
		t.Fatalf("cross-turn burst: %v", m.visible())
	}
}

func TestBrowserBurstSurvivesThought(t *testing.T) {
	t.Setenv("BIV_SCREEN", "")
	rows := checkTrial(t, "en")
	thought := p.Item{ID: "thought", Turn: rows[0].Turn, Kind: p.ItemThinking, State: p.ItemRunning}
	m := New(Options{Workspace: t.TempDir()}, nil)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.printing, m.headerPrinted = true, true
	m.Update(checkTurn(true, []p.Item{rows[0], rows[1], thought}))
	if r := runs(m); len(m.printQueue) != 0 || !r.open[rows[0].ID] || len(r.bursts[rows[0].ID]) != 2 {
		t.Fatalf("a running thought closed the checks: history=%q bursts=%v", m.printQueue, r.bursts)
	}
	thought.State = p.ItemCompleted
	m.Update(checkTurn(true, []p.Item{rows[0], rows[1], thought, rows[2]}))
	if r := runs(m); len(m.printQueue) != 0 || len(r.bursts[rows[0].ID]) != 3 {
		t.Fatalf("the check after the thought started a new run: history=%q bursts=%v", m.printQueue, r.bursts)
	}
	m.Update(checkTurn(true, []p.Item{rows[0], rows[1], thought, rows[2], rows[12]}))
	if len(m.printQueue) != 1 || len(runs(m).bursts[rows[0].ID]) != 3 {
		t.Fatalf("the edit did not close one run of three: history=%q", m.printQueue)
	}
}

func TestBrowserBurstFrames(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	dir := filepath.Join(t.TempDir(), "bookshop")
	for _, lang := range []string{"en", "ko"} {
		rows := checkTrial(t, lang)
		for _, sz := range [][2]int{{80, 24}, {120, 36}} {
			m := New(Options{Language: lang, Workspace: dir, Clock: func() time.Time { return time.Unix(0, 0).UTC() }}, nil)
			m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			for _, stage := range []string{"live", "closed"} {
				if stage == "live" {
					m.Update(checkTurn(true, rows[:7]))
				} else {
					m.Update(checkTurn(false, rows))
				}
				frame := ansi.Strip(m.View().Content)
				lines := strings.Split(frame, "\n")
				if len(lines) != sz[1] {
					t.Fatalf("frame height %d", len(lines))
				}
				for _, l := range lines {
					if ansi.StringWidth(l) > sz[0] {
						t.Fatalf("row wider than %d: %q", sz[0], l)
					}
				}
				checkGolden(t, fmt.Sprintf("browser-%s-%s-%dx%d", stage, lang, sz[0], sz[1]), frame)
			}
		}
	}
}

func burstScope(t *testing.T, line string) []string {
	t.Helper()
	plain := strings.TrimRight(ansi.Strip(line), " ")
	open := strings.LastIndex(plain, " (")
	if open < 0 || !strings.HasSuffix(plain, ")") {
		t.Fatalf("scope is missing or clipped: %q", plain)
	}
	return strings.Split(plain[open+2:len(plain)-1], " · ")
}

func TestBrowserBurstNamesKeyboardCheck(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("NO_COLOR", "1")
	for _, lang := range []string{"en", "ko"} {
		for _, width := range []int{80, 120} {
			rows := slices.Clone(checkTrial(t, lang)[:12])
			keyed := rows[5]
			keyed.Detail = new(*keyed.Detail)
			keyed.Detail.Check = new(*keyed.Detail.Check)
			keyed.Detail.Check.Kind = "keyboard"
			rows[5] = keyed
			m := New(Options{Language: lang, Workspace: t.TempDir()}, nil)
			m.Update(tea.WindowSizeMsg{Width: width, Height: 24})
			m.Update(checkTurn(false, rows))
			c := m.frame.Copy.Browser
			scope := burstScope(t, runs(m).line(m, rows[0].ID))
			count := fmt.Sprintf(c.Checks, len(rows))
			switch {
			case slices.Equal(scope, []string{c.Both, c.Keyboard, count}):
			case slices.Equal(scope, []string{c.Both + m.words(", ", "·") + c.Keyboard, count}) && width == 80:
			default:
				t.Fatalf("%s at %d: scope %q", lang, width, scope)
			}

			only := slices.Clone(rows[:2])
			for k := range only {
				only[k].Detail = new(*only[k].Detail)
				only[k].Detail.Check = &p.CheckDetail{Kind: "keyboard"}
			}
			m.Update(checkTurn(false, only))
			if scope := burstScope(t, runs(m).line(m, only[0].ID)); !slices.Equal(scope, []string{c.Keyboard, fmt.Sprintf(c.Checks, 2)}) {
				t.Fatalf("%s keyboard-only scope %q", lang, scope)
			}
		}
	}
}

func TestBrowserBurstWarnsOnMissedKeyboardTry(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("NO_COLOR", "1")
	for _, lang := range []string{"en", "ko"} {
		m := New(Options{Language: lang, Workspace: t.TempDir()}, nil)
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		var lines []string
		for _, missed := range []bool{false, true} {
			rows := slices.Clone(checkTrial(t, lang)[:2])
			for k := range rows {
				rows[k].Detail = new(*rows[k].Detail)
				rows[k].Detail.Check = &p.CheckDetail{Kind: "keyboard", Missed: missed && k == 1}
			}
			m.Update(checkTurn(false, rows))
			line := strings.TrimRight(ansi.Strip(runs(m).line(m, rows[0].ID)), " ")
			if mark, want := strings.Fields(line)[0], map[bool]string{false: "✓", true: "!"}[missed]; mark != want {
				t.Fatalf("%s missed=%v: mark %q, want %q", lang, missed, mark, want)
			}
			c := m.frame.Copy.Browser
			word := map[bool]string{false: c.Keyboard, true: c.KeyboardMissed}[missed]
			if scope := burstScope(t, line); !slices.Equal(scope, []string{word, fmt.Sprintf(c.Checks, 2)}) {
				t.Fatalf("%s missed=%v: scope %q", lang, missed, scope)
			}
			lines = append(lines, line)
		}
		checkGolden(t, "keyboard-fold-"+lang+"-80", strings.Join(lines, "\n"))
	}
}

func TestBrowserBurstReadsMemberOutput(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	rows := checkTrial(t, "en")[:2]
	rows[0].Open = &p.ItemOpen{Kind: "page"}
	rows[1].Detail.Output = ""
	rows[1].Detail.OutputRef = "large"
	const data = "member output from blob"
	synctest.Test(t, func(t *testing.T) {
		c, _ := detailPeer(t, map[p.BlobRef]string{"large": data})
		m := New(Options{Workspace: t.TempDir(), Connection: c}, nil)
		m.accounts.checked = true
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m.Update(checkTurn(false, rows))
		if m.canOpen(rows[0].ID) || press(m, 'p', true) != nil {
			t.Fatal("burst opened first member's target")
		}
		cmd := press(m, 'o', true)
		if cmd == nil {
			t.Fatal("missing member blob read")
		}
		m.Update(cmd())
		if !strings.Contains(ansi.Strip(strings.Join(m.detail.rows, "\n")), data) {
			t.Fatalf("referenced member output missing: %v", m.detail.rows)
		}
	})
}
