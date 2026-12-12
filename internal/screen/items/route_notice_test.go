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

func routeNoticeItem(provider string) p.Item {
	return p.Item{ID: "switch", Kind: p.ItemNotice, State: p.ItemCompleted, Display: p.Display{Title: "older words", Done: "older words"},
		Detail: &p.ItemDetail{Notice: &p.NoticeDetail{Kind: "route_switch", Provider: provider, Reason: "limit"}}}
}

func TestRouteNoticeDrawsTheDesignerLineWhenTheEngineNamesTheSubscription(t *testing.T) {
	words := parts.Words("en")
	th, l := theme.Resolve(colorprofile.ASCII, true), parts.Measure(80, 24)
	r := items.Renderer{Evidence: words.Evidence, Quiet: words.Quiet}
	got := r.Render(routeNoticeItem("anthropic"), l, th)
	f := parts.Frame{Layout: l, Theme: th}
	f.Copy.Quiet = words.Quiet
	want := parts.RouteNoticeLine(f, parts.RouteNotice{Provider: "anthropic", Reason: "limit"})
	if want == "" || got != want || strings.Contains(ansi.Strip(got), "older words") {
		t.Fatalf("got %q, want %q", ansi.Strip(got), ansi.Strip(want))
	}
	if older := ansi.Strip(r.Render(routeNoticeItem(""), l, th)); !strings.Contains(older, "older words") {
		t.Fatalf("a notice without a subscription lost its words: %q", older)
	}
}

func TestPlanPageHasNoConversationLine(t *testing.T) {
	plan := p.Item{ID: "plan", Kind: p.ItemNotice, State: p.ItemCompleted, Display: p.Display{Done: "older words"},
		Detail: &p.ItemDetail{PlanPage: &p.PlanPageNotice{Provider: "openai", Address: "https://fixture.invalid/plans"}}}
	if !items.Hidden(plan) || items.Hidden(routeNoticeItem("openai")) {
		t.Fatal("only the plan page leaves the conversation to its card")
	}
	r := items.Renderer{Evidence: parts.Words("en").Evidence}
	if got := r.Render(plan, parts.Measure(80, 24), theme.Resolve(colorprofile.ASCII, true)); got != "" {
		t.Fatalf("the plan page drew %q", ansi.Strip(got))
	}
}
