package protocol

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	leadQuoted    = regexp.MustCompile(`"([a-z][a-z0-9_-]*)"`)
	leadSlotNamed = regexp.MustCompile(`model_slot "([a-z][a-z0-9_-]*)"`)
)

func leadNames(pattern *regexp.Regexp, text string) []string {
	var names []string
	for _, m := range pattern.FindAllStringSubmatch(text, -1) {
		if !slices.Contains(names, m[1]) {
			names = append(names, m[1])
		}
	}
	slices.Sort(names)
	return names
}

func TestTheLeadNamesWorkSlotsByTheWorkTheyFit(t *testing.T) {
	base := []string{"plan", "work", "light", "consult"}
	work := append(slices.Clone(base), "frontend", "repair", "research", "review")
	before, text := LeadInstructions(base), LeadInstructions(work)
	if guide := leadSlotGuide(base); guide != "" {
		t.Fatalf("a relay without work slots gets a guide: %q", guide)
	}
	if got := leadNames(leadQuoted, leadSlotGuide(work)); !slices.Equal(got, []string{"frontend", "repair", "research", "review", "work"}) {
		t.Fatalf("the guide names %v", got)
	}
	if strings.Replace(text, leadSlotGuide(work), "", 1) != before {
		t.Fatal("work slots changed more than their guide")
	}
	if got := leadNames(leadQuoted, leadSlotGuide([]string{"explore"})); !slices.Equal(got, []string{"explore"}) {
		t.Fatalf("read-only work alone names %v", got)
	}
	if got := leadNames(leadQuoted, leadSlotGuide([]string{"documents"})); !slices.Equal(got, []string{"documents", "work"}) {
		t.Fatalf("Work tasks alone name %v", got)
	}
	var filled []string
	for _, s := range RecommendedModelSlots() {
		filled = append(filled, s.Name)
	}
	told := leadNames(leadQuoted, leadSlotGuide(filled))
	told = append(told, leadNames(leadSlotNamed, LeadInstructions(filled)+RunTaskSlotInstructions(filled))...)
	if len(told) == 0 {
		t.Fatal("the lead is told no slot")
	}
	for _, slot := range told {
		if !slices.Contains(filled, slot) {
			t.Fatalf("the lead is told to name %q, a slot setup does not fill", slot)
		}
	}
	name := regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	var seen []string
	for _, s := range LeadSlots {
		if !name.MatchString(s.Name) || slices.Contains(seen, s.Name) || s.Mode != "work" && s.Mode != "plan" || s.Use == "" ||
			slices.Contains([]string{"plan", "work", "light", "consult"}, s.Name) {
			t.Fatalf("work slot %+v is not a distinct engine slot with a TASK mode and a use", s)
		}
		seen = append(seen, s.Name)
	}
}

func TestLeadComplexTaskRoles(t *testing.T) {
	slots := []string{"plan", "work", "light", "consult", "engineering", "repair", "research", "review"}
	ordinary := slices.Sorted(maps.Keys(RunTaskSlots(slots)))
	for _, tc := range []struct{ role, slot, mode string }{
		{"complex-requirements", "plan", "plan"},
		{"system-design", "engineering", "work"},
		{"technical-consult", "consult", "plan"},
		{"repeated-failure", "repair", "work"},
		{"deep-research", "research", "plan"},
		{"critical-review", "review", "plan"},
	} {
		t.Run(tc.role, func(t *testing.T) {
			want := fmt.Sprintf("mode %s, model_slot %q, role `%s`", tc.mode, tc.slot, tc.role)
			for _, lead := range []struct {
				name  string
				slots []string
				guide func([]string) string
			}{
				{"relay", slots, LeadInstructions},
				{"ordinary", ordinary, RunTaskSlotInstructions},
			} {
				if slices.Contains(lead.slots, tc.slot) {
					if got := lead.guide(lead.slots); strings.Count(got, tc.role) != 1 || !strings.Contains(got, want) {
						t.Errorf("%s: want exactly one %s", lead.name, want)
					}
				}
				without := slices.DeleteFunc(slices.Clone(lead.slots), func(s string) bool { return s == tc.slot })
				if strings.Contains(lead.guide(without), tc.role) {
					t.Errorf("%s: named role %s without slot %s", lead.name, tc.role, tc.slot)
				}
			}
		})
	}
}
