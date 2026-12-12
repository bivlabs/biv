package parts

import (
	"strings"
	"testing"
	"unicode"

	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestPictureWithheldNotices(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			p := Words(lang).Pictures
			entries := []struct {
				name string
				text string
			}{
				{"PasteWithheld", p.PasteWithheld},
				{"DropAsText", p.DropAsText},
				{"SentTextOnly", p.SentTextOnly},
				{"NothingSent", p.NothingSent},
			}

			forbidden := []string{
				"엔진", "에이전트", "주인님", "비브", "모드", "토큰", "모델", "프롬프트",
				"engine", "agent", "mode", "token", "model", "prompt",
				"never leave", "밖으로 나가지 않", "차단",
			}

			for _, entry := range entries {
				if strings.TrimSpace(entry.text) == "" {
					t.Fatalf("%s.%s is empty", lang, entry.name)
				}
				lower := strings.ToLower(entry.text)
				for _, bad := range forbidden {
					if strings.Contains(lower, bad) {
						t.Errorf("%s.%s contains forbidden term %q: %q", lang, entry.name, bad, entry.text)
					}
				}
				if lang == "ko" {
					if !strings.HasSuffix(entry.text, "요.") {
						t.Errorf("ko.%s must use warm 해요 voice ending in 요.: %q", entry.name, entry.text)
					}
					for _, r := range entry.text {
						if unicode.Is(unicode.Latin, r) {
							t.Errorf("ko.%s contains Latin rune %q: %q", entry.name, r, entry.text)
							break
						}
					}
				}

				line := "  · " + entry.text
				if w := ansi.StringWidth(line); w > 64 {
					t.Errorf("%s.%s exceeds 64-col notice line (%d cells): %q", lang, entry.name, w, line)
				}
				if strings.HasSuffix(entry.text, " ") {
					t.Errorf("%s.%s has trailing space: %q", lang, entry.name, entry.text)
				}
			}

			t.Setenv("NO_COLOR", "")
			profiles := []struct {
				name string
				p    colorprofile.Profile
				dark bool
			}{
				{"truecolor-dark", colorprofile.TrueColor, true},
				{"truecolor-light", colorprofile.TrueColor, false},
				{"ansi256-dark", colorprofile.ANSI256, true},
				{"ansi-dark", colorprofile.ANSI, true},
				{"ascii", colorprofile.ASCII, true},
			}
			for _, entry := range entries {
				raw := "  · " + entry.text
				var ref string
				for _, prof := range profiles {
					th := theme.Resolve(prof.p, prof.dark)
					rendered := th.Dim.Render(ansi.Truncate(raw, 64, "…"))
					plain := ansi.Strip(rendered)
					if prof.p != colorprofile.ASCII && rendered == plain {
						t.Fatalf("%s.%s %s rendered without ANSI color", lang, entry.name, prof.name)
					}
					if plain != raw {
						t.Errorf("%s.%s %s truncated or altered text: got %q, want %q", lang, entry.name, prof.name, plain, raw)
					}
					if ref == "" {
						ref = plain
						continue
					}
					if plain != ref {
						t.Errorf("%s.%s %s differs from truecolor-dark: got %q, want %q", lang, entry.name, prof.name, plain, ref)
					}
				}
			}
		})
	}
}
