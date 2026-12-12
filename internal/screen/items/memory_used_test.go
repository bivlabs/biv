package items_test

import (
	"strings"
	"testing"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestMemoryUsedDrawsTheDesignerLine(t *testing.T) {
	for _, lang := range []string{"ko", "en"} {
		words := parts.Words(lang)
		th, l := theme.Resolve(colorprofile.ASCII, true), parts.Measure(100, 24)
		used := p.Item{ID: "memory", Kind: p.ItemNotice, State: p.ItemCompleted, Display: p.Display{Title: "older words"},
			Detail: &p.ItemDetail{MemoryUsed: &p.MemoryUsed{Count: 3}}}
		got := items.Renderer{Evidence: words.Evidence, Copy: words, Language: lang}.Render(used, l, th)
		want := parts.Frame{Layout: l, Theme: th, Copy: words}.MemoryUsedLine(3)
		if want == "" || got != want || strings.Contains(ansi.Strip(got), "older words") {
			t.Fatalf("%s: got %q, want %q", lang, ansi.Strip(got), ansi.Strip(want))
		}
		t.Logf("%s: %s", lang, ansi.Strip(got))
	}
}
