package parts

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func checkPartsGolden(t *testing.T, name, frame string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if os.Getenv("BIV_SCREEN_GOLDEN_UPDATE") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(frame+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if frame+"\n" != string(data) {
		t.Errorf("FRAME %s mismatch:\ngot:\n%s\nwant:\n%s", name, frame, string(data))
	}
}

func sampleEraseState(lang string, phase MemoryErasePhase, now time.Time) MemoryEraseState {
	notesKO := []string{
		"답변은 짧고 핵심만 먼저 알려 줘",
		"표는 항상 CSV로도 같이 저장해 줘",
		"주말 일정은 캘린더 대신 목록으로 정리해 줘",
		"문서 제목은 날짜를 앞에 붙여서 저장해 줘",
		"영문 메일은 부드러운 존댓말 톤으로 써 줘",
	}
	notesEN := []string{
		"Keep answers short with the takeaway first",
		"Always save tables as CSV as well",
		"Show weekend plans as a list instead of a calendar",
		"Prefix document filenames with the date",
		"Use a warm, concise tone for outgoing emails",
	}
	texts := notesEN
	if lang == "ko" {
		texts = notesKO
	}
	keys := make([]p.MemoryControlKey, len(texts))
	notes := make([]p.MemoryControlNote, len(texts))
	for i, text := range texts {
		k := p.MemoryControlKey{Scope: "workspace", ID: fmt.Sprintf("mem-%d", i+1)}
		keys[i] = k
		notes[i] = p.MemoryControlNote{MemoryControlKey: k, Revision: uint64(i + 1), Content: text}
	}
	s := MemoryEraseState{
		Phase: phase,
		Scope: "workspace",
		Preview: p.MemoryErasePreview{
			Keys:        keys,
			Affected:    4,
			Unreachable: 1,
			Unsupported: []p.MemoryControlKey{{Scope: "workspace", ID: "legacy-1"}},
			ExpiresAt:   now.Add(10 * time.Minute),
			SHA256:      "preview-digest",
		},
		Notes: notes,
		Now:   now,
	}
	if phase == MemoryEraseOutcomePhase {
		s.Outcome = p.MemoryEraseOutcome{
			Erased:    keys[:3],
			Remaining: keys[3:],
			Stopped:   "scope_changed",
		}
	}
	return s
}

func renderMemoryEraseFrame(f Frame, s MemoryEraseState, now time.Time) string {
	f.Full = true
	header := f.Header("bookshop", "", false)
	footer := f.MemoryEraseFooter(s, now)
	cardHeight := max(4, f.Height-len(header)-2)
	card, _ := f.MemoryEraseCard(s, cardHeight)
	return f.Join(header, []string{""}, card, []string{footer}, true)
}

func TestMemoryEraseCopyDerived(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			m := c.MemoryErase
			for _, field := range []string{
				m.Title, m.DoneTitle, m.StoppedTitle,
				m.ScopeUser, m.ScopeFolder, m.ScopeAll, m.ScopeDefault,
				m.Irreversible, m.UntitledNote, m.ConfirmBy, m.Expired,
				m.EraseChoice, m.CancelChoice, m.SelectAction, m.ConfirmAction, m.CloseAction,
				m.MoveHint, m.CancelEsc, m.BackEsc, m.CloseEsc,
				m.StatusConfirm, m.StatusDone, m.StatusStopped,
				m.FooterErase, m.FooterCancel, m.FooterConfirm,
				m.ErasedNone, m.StopScopeChanged, m.StopExpired, m.StopUnconfirmed, m.StopUnexpected,
			} {
				if field == "" {
					t.Fatalf("empty MemoryErase label in %q: %#v", lang, m)
				}
				if strings.Contains(field, "엔진") || strings.Contains(field, "주인님") || strings.Contains(field, "비브") {
					t.Errorf("forbidden term in %q label %q", lang, field)
				}
			}

			if m.ScopeLabel("user") != m.ScopeUser || m.ScopeLabel("workspace") != m.ScopeFolder ||
				m.ScopeLabel("all") != m.ScopeAll || m.ScopeLabel("") != m.ScopeDefault {
				t.Errorf("unexpected ScopeLabel mapping for %q", lang)
			}

			for code, want := range map[string]string{
				"":              "",
				"scope_changed": m.StopScopeChanged,
				"expired":       m.StopExpired,
				"unconfirmed":   m.StopUnconfirmed,
				"other_reason":  m.StopUnexpected,
			} {
				got := m.StopReason(code)
				if got != want {
					t.Errorf("StopReason(%q) = %q, want %q", code, got, want)
				}
				if code != "" && (got == code || (strings.Contains(code, "_") && strings.Contains(got, code))) {
					t.Errorf("StopReason(%q) leaked raw code: %q", code, got)
				}
			}

			f := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}

			secretKey := p.MemoryControlKey{Scope: "user", ID: "raw-id-should-not-show"}
			minimal := MemoryEraseState{
				Phase:   MemoryErasePreviewPhase,
				Scope:   "user",
				Preview: p.MemoryErasePreview{Keys: []p.MemoryControlKey{secretKey}, ExpiresAt: now.Add(5 * time.Minute)},
				Now:     now,
			}
			minCard, _ := f.MemoryEraseCard(minimal, 18)
			minText := ansi.Strip(strings.Join(minCard, "\n"))
			if !strings.Contains(minText, m.Irreversible) || !strings.Contains(minText, m.ScopeUser) ||
				!strings.Contains(minText, m.UntitledNote) || !strings.Contains(minText, fmt.Sprintf(m.ConfirmBy, now.Add(5*time.Minute).Format("15:04"))) {
				t.Errorf("minimal preview card missing expected copy:\n%s", minText)
			}
			if strings.Contains(minText, secretKey.ID) {
				t.Errorf("preview card leaked raw key ID %q:\n%s", secretKey.ID, minText)
			}
			for _, zero := range []string{formatCount(m.Affected, 0), formatCount(m.Unreachable, 0), formatCount(m.Unsupported, 0)} {
				if strings.Contains(minText, zero) {
					t.Errorf("minimal preview card printed zero count %q:\n%s", zero, minText)
				}
			}

			expiredState := minimal
			expiredState.Preview.ExpiresAt = now.Add(-time.Minute)
			expCard, _ := f.MemoryEraseCard(expiredState, 18)
			if expText := ansi.Strip(strings.Join(expCard, "\n")); !strings.Contains(expText, m.Expired) {
				t.Errorf("expired preview missing %q:\n%s", m.Expired, expText)
			}

			active := f
			active.ControlActive = true
			for _, phase := range []MemoryErasePhase{MemoryErasePreviewPhase, MemoryEraseArmedPhase, MemoryEraseOutcomePhase} {
				st := sampleEraseState(lang, phase, now)
				cardRows, _ := active.MemoryEraseCard(st, 20)
				cardText := ansi.Strip(strings.Join(cardRows, "\n"))
				if !strings.Contains(cardText, c.StopControl) {
					t.Errorf("active phase %d card missing %q:\n%s", phase, c.StopControl, cardText)
				}
				footText := ansi.Strip(active.MemoryEraseFooter(st, now))
				if !strings.Contains(footText, c.StopControl) {
					t.Errorf("active phase %d footer missing %q: %q", phase, c.StopControl, footText)
				}
				tiny := active
				tiny.Layout = Measure(52, 12)
				tinyRows, _ := tiny.MemoryEraseCard(st, 12)
				if len(tinyRows) != 2 {
					t.Fatalf("tiny phase %d got %d rows, want 2", phase, len(tinyRows))
				}
				for _, r := range tinyRows {
					if ansi.StringWidth(r) > 52 {
						t.Errorf("tiny phase %d overflow: %q", phase, r)
					}
				}
			}
		})
	}
}

func TestMemoryEraseGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	type scene struct {
		name  string
		phase MemoryErasePhase
		done  bool
		sizes [][2]int
	}
	scenes := []scene{
		{name: "preview", phase: MemoryErasePreviewPhase, sizes: [][2]int{{64, 24}, {80, 24}, {120, 36}}},
		{name: "armed", phase: MemoryEraseArmedPhase, sizes: [][2]int{{64, 24}, {80, 24}, {120, 36}}},
		{name: "outcome-done", phase: MemoryEraseOutcomePhase, done: true, sizes: [][2]int{{80, 24}}},
		{name: "outcome-stopped", phase: MemoryEraseOutcomePhase, sizes: [][2]int{{64, 24}, {80, 24}, {120, 36}}},
	}

	for _, lang := range []string{"ko", "en"} {
		for _, sc := range scenes {
			for _, sz := range sc.sizes {
				w, h := sz[0], sz[1]
				name := fmt.Sprintf("memory-erase-%s-%s-%dx%d", sc.name, lang, w, h)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, h), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					st := sampleEraseState(lang, sc.phase, now)
					if sc.done {
						st.Outcome = p.MemoryEraseOutcome{Erased: st.Preview.Keys}
					}
					frame := ansi.Strip(renderMemoryEraseFrame(f, st, now))
					rows := strings.Split(frame, "\n")
					if len(rows) != h {
						t.Fatalf("got %d rows, want %d", len(rows), h)
					}
					for i, row := range rows {
						if n := ansi.StringWidth(row); n > w {
							t.Errorf("row %d exceeds %d cells (%d): %q", i+1, w, n, row)
						}
					}
					checkPartsGolden(t, name, frame)
				})
			}
		}
	}
}

func TestMemoryEraseStyledGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "")
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name  string
		lang  string
		phase MemoryErasePhase
	}{
		{"preview", "ko", MemoryErasePreviewPhase},
		{"preview", "en", MemoryErasePreviewPhase},
		{"armed", "ko", MemoryEraseArmedPhase},
		{"outcome-stopped", "en", MemoryEraseOutcomePhase},
	}

	for _, tc := range cases {
		for _, mode := range []struct {
			name string
			dark bool
		}{{"dark", true}, {"light", false}} {
			gname := fmt.Sprintf("memory-erase-styled-%s-%s-%s-80x24", tc.name, mode.name, tc.lang)
			t.Run(gname, func(t *testing.T) {
				t.Setenv("BIV_THEME", mode.name)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, mode.dark)}
				st := sampleEraseState(tc.lang, tc.phase, now)
				frame := renderMemoryEraseFrame(f, st, now)
				if !strings.Contains(frame, "\x1b[") {
					t.Fatal("styled frame missing ANSI color sequences")
				}
				rows := strings.Split(frame, "\n")
				if len(rows) != 24 {
					t.Fatalf("got %d rows, want 24", len(rows))
				}
				for i, row := range rows {
					if n := ansi.StringWidth(row); n > 80 {
						t.Errorf("row %d exceeds 80 cells (%d): %q", i+1, n, ansi.Strip(row))
					}
				}
				checkPartsGolden(t, gname, frame)
			})
		}
	}
}
