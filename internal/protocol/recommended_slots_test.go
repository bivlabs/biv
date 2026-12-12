package protocol

import (
	"slices"
	"strings"
	"testing"
)

func TestRecommendedModelSlotRoutes(t *testing.T) {
	want := []struct {
		name              string
		primary, fallback ModelDefault
	}{
		{"plan", ModelDefault{"anthropic", "oauth", "claude-opus-5-5", "xhigh"}, ModelDefault{"openai", "oauth", "gpt-6.3-astra", "xhigh"}},
		{"work", ModelDefault{"openai", "oauth", "gpt-6.2-sol", "xhigh"}, ModelDefault{"anthropic", "oauth", "claude-sonnet-5-5", "xhigh"}},
		{"review", ModelDefault{"anthropic", "oauth", "claude-opus-5-5", "xhigh"}, ModelDefault{"openai", "oauth", "gpt-6.3-astra", "xhigh"}},
		{"light", ModelDefault{"anthropic", "oauth", "claude-haiku-5-5", "high"}, ModelDefault{"openai", "oauth", "gpt-6-luna", "medium"}},
		{"consult", ModelDefault{"openai", "oauth", "gpt-6.3-astra", "max"}, ModelDefault{"anthropic", "oauth", "claude-opus-5-5", "xhigh"}},
		{"engineering", ModelDefault{"openai", "oauth", "gpt-6.3-astra", "xhigh"}, ModelDefault{"anthropic", "oauth", "claude-opus-5-5", "xhigh"}},
		{"frontend", ModelDefault{"anthropic", "oauth", "claude-sonnet-5-5", "max"}, ModelDefault{"openai", "oauth", "gpt-6.2-sol", "xhigh"}},
		{"design", ModelDefault{"openai", "oauth", "gpt-6.3-astra", "xhigh"}, ModelDefault{"anthropic", "oauth", "claude-opus-5-5", "xhigh"}},
		{"repair", ModelDefault{"anthropic", "oauth", "claude-opus-5-5", "xhigh"}, ModelDefault{"openai", "oauth", "gpt-6.3-astra", "xhigh"}},
		{"documents", ModelDefault{"openai", "oauth", "gpt-6.3-astra", "high"}, ModelDefault{"anthropic", "oauth", "claude-opus-5-5", "xhigh"}},
		{"research", ModelDefault{"openai", "oauth", "gpt-6.2-sol", "high"}, ModelDefault{"anthropic", "oauth", "claude-sonnet-5-5", "high"}},
		{"explore", ModelDefault{"openai", "oauth", "gpt-6-luna", "high"}, ModelDefault{"anthropic", "oauth", "claude-haiku-5-5", "high"}},
		{"visual-check", ModelDefault{"anthropic", "oauth", "claude-opus-5-5", "xhigh"}, ModelDefault{"openai", "oauth", "gpt-6.1-terra", "high"}},
	}
	slots := RecommendedModelSlots()
	if len(slots) != len(want) {
		t.Fatalf("got %d slots, want %d", len(slots), len(want))
	}
	for i, tc := range want {
		t.Run(tc.name, func(t *testing.T) {
			s := slots[i]
			if s.Name != tc.name || s.Primary != tc.primary || s.Fallback == nil || *s.Fallback != tc.fallback || s.SwitchAt != 20 || s.StopAt != 3 {
				t.Errorf("slot %d: got %s %+v / %+v at %d/%d, want %s %+v / %+v at 20/3",
					i, s.Name, s.Primary, s.Fallback, s.SwitchAt, s.StopAt, tc.name, tc.primary, tc.fallback)
			}
		})
	}
}

func TestRecommendedModelSlotsCoverTheLeadsWorkAndFallBackAcrossProviders(t *testing.T) {
	slots := RecommendedModelSlots()
	if err := ValidateModelSlots(slots); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range slots {
		names = append(names, s.Name)
		if s.Fallback == nil || s.Fallback.Provider == s.Primary.Provider || s.Primary.Effort == "" || s.Fallback.Effort == "" ||
			strings.Contains(s.Primary.Model, "fable") || strings.Contains(s.Fallback.Model, "fable") {
			t.Fatalf("slot %+v", s)
		}
	}
	want := []string{"plan", "work", "review", "light", "consult"}
	for _, s := range LeadSlots {
		if !slices.Contains(want, s.Name) {
			want = append(want, s.Name)
		}
	}
	slices.Sort(names)
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatalf("slots %v, want %v", names, want)
	}
	if got := RunTaskSlots(names); len(got) != len(LeadSlots)+1 {
		t.Fatalf("Work would list %v", got)
	}
}
