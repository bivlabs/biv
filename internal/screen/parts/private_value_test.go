package parts

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func samplePrivateValue(lang string, length int) PrivateValueState {
	if lang == "ko" {
		return PrivateValueState{
			Host:    "api.example.com",
			Purpose: "날씨 정보를 불러오는 서비스를 연결하려면 이 서비스의 키가 필요해요.",
			Length:  length,
		}
	}
	return PrivateValueState{
		Host:    "api.example.com",
		Purpose: "Connecting the weather service needs a key for this address.",
		Length:  length,
	}
}

func TestPrivateValueCardBehavior(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			pv := c.PrivateValue
			for _, label := range []string{pv.Title, pv.TitleFallback, pv.Badge, pv.HostLabel, pv.Placeholder, pv.Promise, pv.UseKey, pv.SkipKey} {
				if strings.TrimSpace(label) == "" {
					t.Fatalf("empty PrivateValue label in %q", lang)
				}
				for _, bad := range []string{"엔진", "에이전트", "주인님", "비브", "토큰", "모드", "engine", "agent", "token", "secret", "mode"} {
					if strings.Contains(strings.ToLower(label), bad) {
						t.Errorf("forbidden term %q in %q PrivateValue label %q", bad, lang, label)
					}
				}
			}

			for _, width := range []int{64, 80, 120} {
				f := Frame{Layout: Measure(width, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}

				emptyS := samplePrivateValue(lang, 0)
				emptyRows := PrivateValueCard(f, emptyS)
				emptyPlain := ansi.Strip(strings.Join(emptyRows, "\n"))
				for _, want := range []string{emptyS.Host, pv.Badge, pv.HostLabel, pv.Placeholder, pv.UseKey, pv.SkipKey, "▏"} {
					if !strings.Contains(emptyPlain, want) {
						t.Errorf("%dx24 empty card missing %q:\n%s", width, want, emptyPlain)
					}
				}
				if strings.Contains(emptyPlain, "•") {
					t.Errorf("%dx24 empty card unexpectedly drew masking dots:\n%s", width, emptyPlain)
				}
				for i, row := range emptyRows {
					plain := ansi.Strip(row)
					if n := ansi.StringWidth(plain); n > width {
						t.Errorf("%dx24 empty row %d exceeds %d (%d): %q", width, i+1, width, n, plain)
					}
					if strings.HasSuffix(plain, " ") {
						t.Errorf("%dx24 empty row %d has trailing space: %q", width, i+1, plain)
					}
				}

				typedS := samplePrivateValue(lang, 14)
				typedRows := PrivateValueCard(f, typedS)
				typedPlain := ansi.Strip(strings.Join(typedRows, "\n"))
				if !strings.Contains(typedPlain, strings.Repeat("•", 14)+"▏") {
					t.Errorf("%dx24 typed(14) card missing 14 dots + caret:\n%s", width, typedPlain)
				}
				if strings.Contains(typedPlain, pv.Placeholder) {
					t.Errorf("%dx24 typed(14) card kept placeholder:\n%s", width, typedPlain)
				}
				cx, cy := PrivateValueFieldCursor(f, typedS)
				if cy < 0 || cy >= len(typedRows) {
					t.Fatalf("%dx24 cursor y=%d out of range [0,%d)", width, cy, len(typedRows))
				}
				fieldPlain := ansi.Strip(typedRows[cy])
				before, _, ok := strings.Cut(fieldPlain, "▏")
				if !ok || ansi.StringWidth(before) != cx {
					t.Errorf("%dx24 cursor x=%d does not match caret column %d in %q", width, cx, ansi.StringWidth(before), fieldPlain)
				}

				for _, fromEnd := range []int{0, 40, 80} {
					longS := samplePrivateValue(lang, 80)
					longS.CaretFromEnd = fromEnd
					longRows := PrivateValueCard(f, longS)
					if len(longRows) != len(typedRows) {
						t.Errorf("%dx24 long(fromEnd=%d) wrapped field: %d rows vs %d", width, fromEnd, len(longRows), len(typedRows))
					}
					lcx, lcy := PrivateValueFieldCursor(f, longS)
					lField := ansi.Strip(longRows[lcy])
					lBefore, _, lOk := strings.Cut(lField, "▏")
					if !lOk || ansi.StringWidth(lBefore) != lcx {
						t.Errorf("%dx24 long(fromEnd=%d) cursor x=%d != caret col %d in %q", width, fromEnd, lcx, ansi.StringWidth(lBefore), lField)
					}
					if width <= 80 && !strings.Contains(lField, "…") {
						t.Errorf("%dx24 long(fromEnd=%d) missing overflow ellipsis: %q", width, fromEnd, lField)
					}
					for i, row := range longRows {
						if n := ansi.StringWidth(ansi.Strip(row)); n > width {
							t.Errorf("%dx24 long row %d exceeds %d (%d): %q", width, i+1, width, n, ansi.Strip(row))
						}
					}
				}
			}

			fCtrl := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true), ControlActive: true}
			ctrlPlain := ansi.Strip(strings.Join(PrivateValueCard(fCtrl, PrivateValueState{Length: 4}), "\n"))
			if !strings.Contains(ctrlPlain, pv.TitleFallback) {
				t.Errorf("empty host missing fallback title %q:\n%s", pv.TitleFallback, ctrlPlain)
			}
			if !strings.Contains(ctrlPlain, c.StopControl) || strings.Contains(ctrlPlain, pv.SkipKey) {
				t.Errorf("active control should override Esc with %q:\n%s", c.StopControl, ctrlPlain)
			}

			for _, width := range []int{52, 36} {
				fTiny := Frame{Layout: Measure(width, 12), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
				for _, n := range []int{0, 12, 80} {
					s := samplePrivateValue(lang, n)
					rows := PrivateValueCard(fTiny, s)
					if len(rows) != 3 {
						t.Errorf("tiny %d len=%d returned %d rows, want 3", width, n, len(rows))
					}
					for i, row := range rows {
						plain := ansi.Strip(row)
						if w := ansi.StringWidth(plain); w > width {
							t.Errorf("tiny %d len=%d row %d exceeds %d (%d): %q", width, n, i+1, width, w, plain)
						}
					}
				}
			}

			t.Setenv("NO_COLOR", "")
			for _, n := range []int{0, 14} {
				var ref string
				for _, prof := range []struct {
					name string
					p    colorprofile.Profile
					dark bool
				}{
					{"truecolor-dark", colorprofile.TrueColor, true},
					{"truecolor-light", colorprofile.TrueColor, false},
					{"ansi256-dark", colorprofile.ANSI256, true},
					{"ansi-dark", colorprofile.ANSI, true},
					{"ascii", colorprofile.ASCII, true},
				} {
					f := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(prof.p, prof.dark)}
					out := strings.Join(PrivateValueCard(f, samplePrivateValue(lang, n)), "\n")
					plain := ansi.Strip(out)
					if prof.p != colorprofile.ASCII && out == plain {
						t.Fatalf("%s len=%d rendered without ANSI color", prof.name, n)
					}
					if ref == "" {
						ref = plain
						continue
					}
					if plain != ref {
						t.Errorf("%s len=%d text differs from truecolor-dark:\ngot:\n%s\nwant:\n%s", prof.name, n, plain, ref)
					}
				}
			}
		})
	}
}

func TestPrivateValueGoldens(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")

	checkNoColor := func(t *testing.T, name, lang string, width, height int, rows []string) {
		t.Helper()
		for i, row := range rows {
			plain := ansi.Strip(row)
			if n := ansi.StringWidth(plain); n > width {
				t.Errorf("row %d exceeds %d cells (%d): %q", i+1, width, n, plain)
			}
			if strings.HasSuffix(plain, " ") {
				t.Errorf("row %d has trailing space: %q", i+1, plain)
			}
			rows[i] = plain
		}
		checkPartsGolden(t, name, strings.Join(rows, "\n"))
	}

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			for _, width := range []int{64, 80} {
				f := Frame{Layout: Measure(width, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				emptyName := fmt.Sprintf("private-value-empty-%s-%dx24", lang, width)
				t.Run(emptyName, func(t *testing.T) {
					checkNoColor(t, emptyName, lang, width, 24, PrivateValueCard(f, samplePrivateValue(lang, 0)))
				})
				typedName := fmt.Sprintf("private-value-typed-%s-%dx24", lang, width)
				t.Run(typedName, func(t *testing.T) {
					checkNoColor(t, typedName, lang, width, 24, PrivateValueCard(f, samplePrivateValue(lang, 14)))
				})
			}

			longName := fmt.Sprintf("private-value-long-%s-64x24", lang)
			t.Run(longName, func(t *testing.T) {
				f := Frame{Layout: Measure(64, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				checkNoColor(t, longName, lang, 64, 24, PrivateValueCard(f, samplePrivateValue(lang, 80)))
			})

			tinyName := fmt.Sprintf("private-value-tiny-%s-52x12", lang)
			t.Run(tinyName, func(t *testing.T) {
				f := Frame{Layout: Measure(52, 12), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				rows := append(PrivateValueCard(f, samplePrivateValue(lang, 0)), "")
				rows = append(rows, PrivateValueCard(f, samplePrivateValue(lang, 14))...)
				checkNoColor(t, tinyName, lang, 52, 12, rows)
			})
		}
	})

	t.Run("styled", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		for _, tc := range []struct {
			lang, mode string
			dark       bool
		}{
			{"ko", "dark", true},
			{"ko", "light", false},
			{"en", "dark", true},
			{"en", "light", false},
		} {
			name := fmt.Sprintf("private-value-styled-%s-%s-80x24", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				t.Setenv("BIV_THEME", tc.mode)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				rows := PrivateValueCard(f, samplePrivateValue(tc.lang, 14))
				out := strings.Join(rows, "\n")
				if !strings.Contains(out, "\x1b[38;2;") {
					t.Fatal("styled private-value card missing ANSI sequences")
				}
				for i, row := range rows {
					if n := ansi.StringWidth(row); n > 80 {
						t.Errorf("row %d exceeds 80 cells (%d): %q", i+1, n, ansi.Strip(row))
					}
				}
				checkPartsGolden(t, name, out)
			})
		}
	})
}
