package looprules

import (
	"slices"
	"testing"
)

func TestResearchBudget(t *testing.T) {
	for _, tc := range []struct {
		left        float64
		known       bool
		stop, reads int
	}{
		{0, false, 15, 4}, {100, true, 0, 8}, {50, true, 0, 8}, {49.999, true, 0, 4},
		{20, true, 0, 4}, {19.999, true, 0, 2}, {5.001, true, 0, 2},
		{5, true, 0, 0}, {0, true, 0, 0}, {14, true, 10, 0}, {15, true, 10, 0},
		{15.001, true, 10, 2}, {20, true, 15, 0}, {50, true, 45, 0}, {50.001, true, 45, 8},
	} {
		if got := ResearchBudget(tc.left, tc.known, tc.stop); got != tc.reads {
			t.Errorf("left %g, known %v, stop %d: got %d, want %d", tc.left, tc.known, tc.stop, got, tc.reads)
		}
	}
}

func TestExperience(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		before                     Experience
		inferred, correction, want ExperienceLevel
	}{
		{"new user", Experience{}, "", "", Novice},
		{"unrecognized record", Experience{Inferred: "other"}, "", "", Novice},
		{"learn quietly", Experience{}, Some, "", Some},
		{"revise inference", Experience{Inferred: Some}, Experienced, "", Experienced},
		{"no signal", Experience{Inferred: Some}, "", "", Some},
		{"unknown signal", Experience{Inferred: Experienced}, "unknown", "", Experienced},
		{"user correction", Experience{}, Experienced, Novice, Novice},
		{"respect correction across turns", Experience{Correction: Novice}, Experienced, "", Novice},
		{"invalid correction ignored", Experience{Correction: Some}, Experienced, "unknown", Some},
		{"user revises correction", Experience{Correction: Novice}, "", Experienced, Experienced},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.before.Update(tc.inferred, tc.correction).Level(); got != tc.want {
				t.Fatalf("level = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCompletionVerdict(t *testing.T) {
	both := []Gap{{Code: "missing_check"}, {"missing_rendered_look", "app.tsx"}}
	for _, tc := range []struct {
		name   string
		facts  CompletionFacts
		repair bool
		gaps   []Gap
	}{
		{"clean", CompletionFacts{}, false, nil},
		{"settled list", CompletionFacts{Todos: []Todo{{Status: Done}, {Status: Dropped}}}, false, nil},
		{"open list", CompletionFacts{Todos: []Todo{{ID: "next", Status: Pending}, {ID: "now", Status: Doing}}}, true, []Gap{{"open_todo", "next"}, {"open_todo", "now"}}},
		{"all audit findings", CompletionFacts{AuditFindings: []string{"unbacked_claim", "placeholder", "skipped_test"}}, true, []Gap{{"audit_finding", "unbacked_claim"}, {"audit_finding", "placeholder"}, {"audit_finding", "skipped_test"}}},
		{"no writes", CompletionFacts{Kind: Change}, false, nil},
		{"plan only", CompletionFacts{Kind: PlanOnly, WrittenFiles: []string{"x.go"}}, false, nil},
		{"no check", CompletionFacts{Kind: Change, WrittenFiles: []string{"x.go"}}, true, []Gap{{Code: "missing_check"}}},
		{"command checked", CompletionFacts{Kind: Change, WrittenFiles: []string{"x.go"}, PassedCheckAfterWrite: true}, false, nil},
		{"screen without browser", CompletionFacts{Kind: Change, WrittenFiles: []string{"x.vue"}, PassedCheckAfterWrite: true}, false, nil},
		{"rendered check", CompletionFacts{Kind: Change, WrittenFiles: []string{"x.vue"}, BrowserAvailable: true, RenderedAfterWrite: true}, false, nil},
		{"first repair", CompletionFacts{Kind: Change, WrittenFiles: []string{"app.tsx"}, BrowserAvailable: true}, true, both},
		{"second repair", CompletionFacts{Kind: Change, WrittenFiles: []string{"app.tsx"}, BrowserAvailable: true, RepairRounds: 1}, true, both},
		{"settle with gaps", CompletionFacts{Kind: Change, WrittenFiles: []string{"app.tsx"}, BrowserAvailable: true, RepairRounds: 2}, false, both},
		{"already exhausted", CompletionFacts{AuditFindings: []string{"placeholder"}, RepairRounds: 3}, false, []Gap{{"audit_finding", "placeholder"}}},
		{"repaired", CompletionFacts{RepairRounds: 1}, false, nil},
		{"all reasons together", CompletionFacts{Kind: Change, AuditFindings: []string{"placeholder"}, Todos: []Todo{{ID: "t", Status: Doing}}, WrittenFiles: []string{"app.tsx"}, BrowserAvailable: true, RepairRounds: 2}, false, []Gap{{"audit_finding", "placeholder"}, {"open_todo", "t"}, {Code: "missing_check"}, {"missing_rendered_look", "app.tsx"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Complete(tc.facts)
			if got.Repair != tc.repair || !slices.Equal(got.Gaps, tc.gaps) {
				t.Fatalf("got %+v, want repair %v gaps %v", got, tc.repair, tc.gaps)
			}
		})
	}
	for _, tc := range []struct {
		file   string
		screen bool
	}{
		{"view.HTML", true}, {"view.css", true}, {"view.jsx", true}, {"view.tsx", true}, {"view.vue", true}, {"view.svelte", true}, {"view.tsx.bak", false},
	} {
		got := Complete(CompletionFacts{Kind: Change, WrittenFiles: []string{"main.go", tc.file}, BrowserAvailable: true, PassedCheckAfterWrite: true})
		var want []Gap
		if tc.screen {
			want = []Gap{{"missing_rendered_look", tc.file}}
		}
		if got.Repair != tc.screen || !slices.Equal(got.Gaps, want) {
			t.Errorf("screen check for %q: %+v", tc.file, got)
		}
	}
}
