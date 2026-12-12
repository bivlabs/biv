package items_test

import (
	"strings"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func routeReportItem(why string) p.Item {
	reset := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	return p.Item{ID: "route", Kind: p.ItemNotice, State: p.ItemCompleted,
		Display: p.Display{Title: "older title", Done: "older title", Summary: "older words", Next: "older choice"},
		Detail:  &p.ItemDetail{Route: &p.RouteReport{Asked: "openai", Why: why, ResetAt: &reset, Choices: []string{"wait_for_reset", "change_plan"}}}}
}

func TestRouteReportItemDrawsTheLookPart(t *testing.T) {
	for _, lang := range []string{"en", "ko"} {
		words := parts.Words(lang)
		th, l := theme.Resolve(colorprofile.ASCII, true), parts.Measure(80, 24)
		now := time.Date(2026, 11, 28, 1, 0, 0, 0, time.UTC)
		r := items.Renderer{Evidence: words.Evidence, Route: words.RouteReport, Language: lang, Now: now}
		i := routeReportItem("plan_stopped")
		f := parts.Frame{Layout: l, Theme: th}
		f.Copy.RouteReport = words.RouteReport
		want := strings.Join(parts.RouteReportNote(f, items.RouteReportInput(*i.Detail.Route, now, lang)), "\n")
		if got := r.Render(i, l, th); want == "" || got != want || items.Hidden(i) {
			t.Fatalf("%s: got %q, want %q", lang, ansi.Strip(got), ansi.Strip(want))
		}
		if older := ansi.Strip(r.Render(routeReportItem(""), l, th)); !strings.Contains(older, "older words older choice") {
			t.Fatalf("%s: lost the engine's words: %q", lang, older)
		}
	}
}

func TestRouteReportResetReadsLikeTheLimitsCard(t *testing.T) {
	now := time.Date(2026, 11, 28, 1, 0, 0, 0, time.UTC)
	reset := time.Date(2026, 11, 30, 6, 0, 0, 0, time.UTC)
	for _, lang := range []string{"en", "ko"} {
		got := items.RouteReportInput(p.RouteReport{Why: "plan_stopped", ResetAt: &reset}, now, lang).ResetAt
		if want := parts.ResetTime(parts.Words(lang), reset, now); want == "" || got != want {
			t.Fatalf("%s: %q, want %q", lang, got, want)
		}
		if got := items.RouteReportInput(p.RouteReport{Why: "plan_stopped"}, now, lang).ResetAt; got != "" {
			t.Fatalf("%s: unknown reset named %q", lang, got)
		}
	}
}
