package provider_test

import (
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestMaskAccountNeverReturnsTheWholeFact(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"ab" + "cdef@example.com", "ab•••@example.com"},
		{"ab@example.com", "a•••@example.com"},
		{"a@example.com", "•••@example.com"},
		{"acct-1234-5678", "ac•••"},
		{"x", "•••"},
		{"", ""},
		{"two words@example.com", ""},
		{"line\nbreak", ""},
		{"@example.com", "@e•••"},
	} {
		got := provider.MaskAccount(tc.raw)
		if got != tc.want {
			t.Fatalf("MaskAccount(%q) = %q, want %q", tc.raw, got, tc.want)
		}
		if local, _, _ := strings.Cut(tc.raw, "@"); len(local) > 2 && strings.Contains(got, local) {
			t.Fatalf("MaskAccount(%q) kept the account name", tc.raw)
		}
	}
}

func TestPlanPageNamesOnlyTheTwoSubscriptions(t *testing.T) {
	if provider.PlanPage(provider.OpenAI) != provider.ChatGPTPlanPage || provider.PlanPage(provider.Anthropic) != provider.ClaudePlanPage ||
		provider.PlanPage("other") != "" || provider.ChatGPTPlanPage == "" || provider.ClaudePlanPage == "" {
		t.Fatal("plan pages")
	}
}
