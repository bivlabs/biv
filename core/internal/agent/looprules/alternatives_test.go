package looprules

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func alternativesFixture() *Alternatives {
	return &Alternatives{Options: []Alternative{
		{ID: "static", Approach: "One static page", TradeOff: "Quick, but no sign-in"},
		{ID: "app", Approach: "A small web app", TradeOff: "Sign-in, but slower to build"},
	}, Recommended: "static", Why: "Nothing asks for accounts", By: ByBiv}
}

func alternativesBrief() Brief {
	return Brief{Kind: Change, Goal: "Build", ForWhom: "Reader", DoneWhen: []string{"Built"}, Scale: Feature,
		Alternatives: alternativesFixture()}
}

func TestBriefAlternatives(t *testing.T) {
	han := func(n int) string { return strings.Repeat("한", n) }
	third := Alternative{ID: "sheet", Approach: "A shared sheet", TradeOff: "No build, but plain"}
	for _, tc := range []struct {
		name string
		edit func(*Brief)
		ok   bool
	}{
		{"two with one recommended", func(*Brief) {}, true},
		{"three", func(b *Brief) { b.Alternatives.Options = append(b.Alternatives.Options, third) }, true},
		{"new product plan", func(b *Brief) { b.Kind, b.Scale = PlanOnly, NewProduct }, true},
		{"picked by the person", func(b *Brief) { b.Alternatives.Recommended, b.Alternatives.By = "app", ByPerson }, true},
		{"feature without", func(b *Brief) { b.Alternatives = nil }, false},
		{"new product plan without", func(b *Brief) { b.Kind, b.Scale, b.Alternatives = PlanOnly, NewProduct, nil }, false},
		{"one option", func(b *Brief) { b.Alternatives.Options = b.Alternatives.Options[:1] }, false},
		{"four options", func(b *Brief) {
			b.Alternatives.Options = append(b.Alternatives.Options, third, Alternative{ID: "doc", Approach: "A document", TradeOff: "Simple"})
		}, false},
		{"recommended not an option", func(b *Brief) { b.Alternatives.Recommended = "other" }, false},
		{"no recommendation", func(b *Brief) { b.Alternatives.Recommended = "" }, false},
		{"same ID twice", func(b *Brief) { b.Alternatives.Options[1].ID = "static" }, false},
		{"same approach in other words", func(b *Brief) { b.Alternatives.Options[1].Approach = " one  STATIC page" }, false},
		{"bad ID", func(b *Brief) { b.Alternatives.Options[1].ID, b.Alternatives.Recommended = "a b", "a b" }, false},
		{"no by", func(b *Brief) { b.Alternatives.By = "" }, false},
		{"unknown by", func(b *Brief) { b.Alternatives.By = "model" }, false},
		{"small change with", func(b *Brief) { b.Scale = SmallChange }, false},
		{"answer with", func(b *Brief) { b.Kind, b.Scale = Answer, "" }, false},
		{"small change without", func(b *Brief) { b.Scale, b.Alternatives = SmallChange, nil }, true},
		{"answer without", func(b *Brief) { b.Kind, b.Scale, b.Alternatives = Answer, "", nil }, true},
		{"approach 80", func(b *Brief) { b.Alternatives.Options[0].Approach = han(80) }, true},
		{"approach 81", func(b *Brief) { b.Alternatives.Options[0].Approach = han(81) }, false},
		{"blank approach", func(b *Brief) { b.Alternatives.Options[0].Approach = " " }, false},
		{"trade-off 120", func(b *Brief) { b.Alternatives.Options[0].TradeOff = han(120) }, true},
		{"trade-off 121", func(b *Brief) { b.Alternatives.Options[0].TradeOff = han(121) }, false},
		{"no trade-off", func(b *Brief) { b.Alternatives.Options[1].TradeOff = "" }, false},
		{"why 160", func(b *Brief) { b.Alternatives.Why = han(160) }, true},
		{"why 161", func(b *Brief) { b.Alternatives.Why = han(161) }, false},
		{"no why", func(b *Brief) { b.Alternatives.Why = "" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := alternativesBrief()
			tc.edit(&b)
			err := b.Validate()
			if tc.ok && err != nil || !tc.ok && !errors.Is(err, errAlternatives) {
				t.Fatalf("Validate() = %v, want valid %v", err, tc.ok)
			}
		})
	}
	for _, edit := range []func(*Brief){func(b *Brief) { b.Scale = "" }, func(b *Brief) { b.Scale, b.Alternatives = "", nil }} {
		b := alternativesBrief()
		edit(&b)
		if err := b.Validate(); !errors.Is(err, errScale) {
			t.Fatalf("no scale: Validate() = %v", err)
		}
	}
}

func TestBriefAlternativesRevision(t *testing.T) {
	brief := func(recommended, by string) Brief {
		b := alternativesBrief()
		b.Alternatives.Recommended, b.Alternatives.By = recommended, by
		return b
	}
	for _, tc := range []struct {
		name            string
		before, after   Brief
		ok              bool
		sameConfirmWork bool
	}{
		{"Biv changes its own pick", brief("static", ByBiv), brief("app", ByBiv), true, true},
		{"the person picks another", brief("static", ByBiv), brief("app", ByPerson), true, true},
		{"the person picks again", brief("app", ByPerson), brief("static", ByPerson), true, true},
		{"Biv overrules the person", brief("app", ByPerson), brief("static", ByBiv), false, true},
		{"Biv keeps the way but not whose pick", brief("app", ByPerson), brief("app", ByBiv), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.after.CheckRevision(tc.before, nil, nil)
			if tc.ok && err != nil || !tc.ok && !errors.Is(err, errAlternatives) {
				t.Fatalf("CheckRevision() = %v, want valid %v", err, tc.ok)
			}
			if (ConfirmKey(tc.after) == ConfirmKey(tc.before)) != tc.sameConfirmWork {
				t.Fatal("a different way changed which work the person's yes covers")
			}
		})
	}
	dropped := brief("app", ByPerson)
	dropped.Alternatives = nil
	if err := dropped.CheckRevision(brief("app", ByPerson), nil, nil); !errors.Is(err, errAlternatives) {
		t.Fatalf("dropping the person's pick: %v", err)
	}
}

func TestBriefAlternativesJSON(t *testing.T) {
	var old Brief
	raw := `{"kind":"change","goal":"Build","goal_id":"board","for_whom":"Reader","done_when":["Built"],"finish_ids":["built"],"files_estimate":2,"scale":"feature"}`
	if err := json.Unmarshal([]byte(raw), &old); err != nil || old.Alternatives != nil || !ConfirmsFirst(old) {
		t.Fatalf("stored feature brief: %+v, %v", old, err)
	}
	withWays := old
	withWays.Alternatives = alternativesFixture()
	if ConfirmKey(old) != ConfirmKey(withWays) {
		t.Fatal("alternatives changed the confirmed work of a stored brief")
	}
	if data, err := json.Marshal(Brief{Kind: Change, Scale: SmallChange}); err != nil || strings.Contains(string(data), `"alternatives"`) {
		t.Fatalf("absent alternatives written: %s, %v", data, err)
	}
	var b Brief
	ways := `{"kind":"plan_only","goal":"Plan","for_whom":"Reader","done_when":["Planned"],"files_estimate":0,"scale":"new_product",
		"alternatives":{"options":[{"id":"static","approach":"One page","trade_off":"Quick"},{"id":"app","approach":"An app","trade_off":"Slow"}],
		"recommended":"app","why":"Accounts","by":"person"}}`
	if err := json.Unmarshal([]byte(ways), &b); err != nil || b.Validate() != nil || !b.Alternatives.PickedByPerson() ||
		b.Alternatives.Options[1] != (Alternative{"app", "An app", "Slow"}) {
		t.Fatalf("decode: %+v, %v", b.Alternatives, err)
	}
}
