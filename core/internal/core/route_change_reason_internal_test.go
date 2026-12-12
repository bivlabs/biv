package core

import "testing"

func TestRouteChangeReasonNamesOnlyWordsAndPlanLines(t *testing.T) {
	fallback := func(reason string) *ModelChoice {
		return &ModelChoice{Slot: "work", Candidate: "fallback", Reason: reason}
	}
	for _, tc := range []struct {
		name    string
		request Request
		want    string
	}{
		{"chosen in words", Request{AllowRouteChange: true, RouteAsked: true}, "asked"},
		{"below the switch line", Request{ModelSlot: "work", ModelChoice: fallback("primary_low")}, "limit"},
		{"at the stop line", Request{ModelSlot: "work", ModelChoice: fallback("primary_stopped")}, "limit"},
		{"primary signed out", Request{ModelSlot: "work", ModelChoice: fallback("primary_unavailable")}, ""},
		{"back on the primary", Request{ModelSlot: "work", ModelChoice: &ModelChoice{Slot: "work", Candidate: "primary", Reason: "primary"}}, ""},
		{"a route change asked by no one", Request{AllowRouteChange: true}, ""},
	} {
		if got := routeChangeReason(tc.request); got != tc.want {
			t.Fatalf("%s: reason %q, want %q", tc.name, got, tc.want)
		}
	}
}
