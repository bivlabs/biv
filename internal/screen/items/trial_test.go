package items_test

import (
	"testing"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
)

func trialFrame(spin int) parts.Frame {
	return parts.Frame{Layout: parts.Measure(80, 24), Theme: theme.Resolve(colorprofile.ASCII, true), Copy: parts.Words("en"), Spin: spin}
}

func trialRender(i p.Item, spin int) string {
	f := trialFrame(spin)
	return items.Renderer{Copy: f.Copy, Spin: spin}.Render(i, f.Layout, f.Theme)
}

func TestTrialRowsFollowTheirState(t *testing.T) {
	way := "A static layout"
	part := func(state p.ItemState) p.Item {
		return p.Item{Kind: p.ItemPart, State: state, Display: p.Display{Title: "Try it"},
			Detail: &p.ItemDetail{Part: &p.PartDetail{}, Trial: &p.TrialDetail{Way: way}}}
	}
	opened := p.Item{Kind: p.ItemNotice, State: p.ItemCompleted, Detail: &p.ItemDetail{Trial: &p.TrialDetail{Way: way, Opened: true}}}
	for _, tc := range []struct {
		item p.Item
		want parts.TrialState
	}{{part(p.ItemRunning), parts.TrialMaking}, {part(p.ItemCompleted), parts.TrialReady}, {opened, parts.TrialOpened}} {
		want := parts.TrialLine(trialFrame(3), parts.Trial{Way: way, State: tc.want})
		if got := trialRender(tc.item, 3); got != want || want == "" {
			t.Fatalf("%s: drew %q, want %q", tc.want, got, want)
		}
	}
	pick := p.Item{Kind: p.ItemNotice, State: p.ItemCompleted, Detail: &p.ItemDetail{TrialPick: &p.TrialPickDetail{Kept: way, PutAway: 2}}}
	if got, want := trialRender(pick, 0), parts.TrialPickLine(trialFrame(0), parts.TrialPick{Kept: way, PutAway: 2}); got != want || want == "" {
		t.Fatalf("pick receipt %q, want %q", got, want)
	}
	failed := trialRender(part(p.ItemFailed), 0)
	for _, s := range []parts.TrialState{parts.TrialMaking, parts.TrialReady, parts.TrialOpened} {
		if failed == parts.TrialLine(trialFrame(0), parts.Trial{Way: way, State: s}) {
			t.Fatalf("a failed trial drew the %s line", s)
		}
	}
	plain := part(p.ItemRunning)
	plain.Detail.Trial = nil
	if !items.TrialPart(part(p.ItemRunning)) || items.TrialPart(plain) || items.TrialPart(opened) {
		t.Fatal("TrialPart marks the wrong items")
	}
}
