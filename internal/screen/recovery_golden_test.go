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
	"github.com/bivlabs/biv/internal/screen/conn"
	"github.com/charmbracelet/x/ansi"
)

func TestRecoveryFrames(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("NO_COLOR", "1")
	for _, lang := range []string{"en", "ko"} {
		for _, size := range [][2]int{{80, 24}, {120, 36}} {
			for _, kind := range []string{"tool", "turn", "unknown", "lost", "reconnecting", "reconnected"} {
				m := New(Options{Thread: "thread", Workspace: "bookshop", Language: lang, DraftDir: t.TempDir()}, nil)
				m.now = func() time.Time { return time.Unix(3600, 0).UTC() }
				m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				d := p.Display{Title: m.words("The page didn't open.", "페이지가 열리지 않았어요."), Next: m.words("Check the address.", "주소를 확인해 주세요.")}
				i := p.Item{ID: "private-item", Turn: "private-turn", Kind: p.ItemTool, State: p.ItemFailed, Display: d, Detail: &p.ItemDetail{Output: "private-output"}}
				s := detailState(i)
				switch kind {
				case "tool":
					m.Update(s)
				case "unknown":
					i.State = p.ItemResultUnknown
					i.Display = p.Display{Title: m.words("Send the page", "페이지 보내기"), Done: m.words("Couldn't tell if the page was sent.", "페이지가 보내졌는지 알 수 없어요.")}
					m.Update(detailState(i))
				case "turn":
					s.Items, s.Order = nil, nil
					s.FailedTurns = map[p.ThreadID]p.Turn{"thread": {State: p.TurnFailed, Display: p.Display{Title: m.words("Work stopped.", "작업이 멈췄어요."), Next: m.words("You can ask me to try again.", "다시 해 달라고 말씀해 주세요.")}}}
					m.Update(s)
				default:
					i.State = p.ItemRunning
					i.Display = p.Display{Doing: m.words("Checking the page", "페이지를 확인하고 있어요.")}
					s = detailState(i)
					s.ActiveTurns = map[p.TurnID]p.Turn{i.Turn: {ID: i.Turn, Thread: "thread"}}
					m.Update(s)
					m.Update(tea.PasteMsg{Content: m.words("Keep the address", "주소는 그대로 두세요")})
					m.Update(conn.Event{Disconnected: conn.ErrDisconnected})
					if kind != "lost" {
						m.Update(conn.Event{Reconnecting: true})
					}
					if kind == "reconnected" {
						m.Update(conn.Event{Attach: &p.AttachResult{Mode: p.AttachReplay, From: s.Seq, Seq: s.Seq, Incarnation: s.Incarnation}})
					}
				}
				frame := ansi.Strip(m.View().Content)
				rows := strings.Split(frame, "\n")
				if len(rows) != size[1] || strings.Contains(frame, "private-") {
					t.Fatalf("invalid %s frame:\n%s", kind, frame)
				}
				for _, row := range rows {
					if ansi.StringWidth(row) > size[0] {
						t.Fatalf("overflow: %q", row)
					}
				}
				name := fmt.Sprintf("recovery-%s-%s-%dx%d", kind, lang, size[0], size[1])
				if os.Getenv("BIV_UPDATE_RECOVERY_GOLDENS") == "1" {
					if err := os.WriteFile(filepath.Join("testdata", name+".golden"), []byte(frame+"\n"), 0644); err != nil {
						t.Fatal(err)
					}
				}
				checkGolden(t, name, frame)
			}
		}
	}
}

func TestRecoveryHelpAvailability(t *testing.T) {
	for _, phase := range []linkPhase{lost, reconnecting, unavailable} {
		m, _, _, gates := gateFixture(t, "ko")
		m.link = phase
		hint := "? " + m.frame.Copy.Help
		hasHint := func() bool {
			row := ansi.Strip(recoveryFooter(m))
			if ansi.StringWidth(row) != m.frame.Width {
				t.Fatalf("phase %d: bar is not full width", phase)
			}
			return strings.HasSuffix(row, hint)
		}
		if !hasHint() {
			t.Fatalf("phase %d: empty input lost its help shortcut", phase)
		}
		typeKeys(m, "?")
		if !m.help {
			t.Fatalf("phase %d: advertised shortcut did not open help", phase)
		}
		press(m, tea.KeyEscape, false)
		m.insert("x")
		if hasHint() {
			t.Fatalf("phase %d: hint shown for a draft", phase)
		}
		typeKeys(m, "?")
		if m.help || m.input.text != "x?" {
			t.Fatalf("phase %d: key did not edit the draft", phase)
		}
		m.input = editor{}
		m.sending = true
		if hasHint() {
			t.Fatalf("phase %d: hint shown during send", phase)
		}
		status := strings.TrimRight(ansi.Strip(recoveryFooter(m)), " ")
		m.sending = false
		m.frame.Width = ansi.StringWidth(status + hint)
		if hasHint() || strings.TrimRight(ansi.Strip(recoveryFooter(m)), " ") != status {
			t.Fatalf("phase %d: narrow bar displaced the status", phase)
		}
		m.frame.Width++
		if !hasHint() {
			t.Fatalf("phase %d: hint missing at exact fit", phase)
		}
		m.Update(gates)
		if m.gates.front() == nil || hasHint() {
			t.Fatalf("phase %d: expected a gate with no recovery shortcut", phase)
		}
	}
}
