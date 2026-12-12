package looprules

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
)

func TestBrief(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Brief)
		ok   bool
	}{
		{"one outcome", func(*Brief) {}, true},
		{"answer", func(b *Brief) { b.Kind, b.Scale = Answer, "" }, true},
		{"plan only", func(b *Brief) { b.Kind = PlanOnly }, true},
		{"unknown kind", func(b *Brief) { b.Kind = "" }, false},
		{"missing goal", func(b *Brief) { b.Goal = "  " }, false},
		{"missing audience", func(b *Brief) { b.ForWhom = "" }, false},
		{"zero outcomes", func(b *Brief) { b.DoneWhen = nil }, false},
		{"eight outcomes", func(b *Brief) { b.DoneWhen = strings.Fields(strings.Repeat("checked ", 8)) }, true},
		{"nine outcomes", func(b *Brief) { b.DoneWhen = strings.Fields(strings.Repeat("checked ", 9)) }, false},
		{"blank outcome", func(b *Brief) { b.DoneWhen = []string{" "} }, false},
		{"eight choices", func(b *Brief) { b.OpenChoices = strings.Fields("a b c d e f g h") }, true},
		{"nine choices", func(b *Brief) { b.OpenChoices = strings.Fields("a b c d e f g h i") }, false},
		{"blank choice", func(b *Brief) { b.OpenChoices = []string{""} }, false},
		{"untrimmed choice", func(b *Brief) { b.OpenChoices = []string{"layout "} }, false},
		{"repeated choice", func(b *Brief) { b.OpenChoices = []string{"layout", "layout"} }, false},
		{"negative estimate", func(b *Brief) { b.FilesEstimate = -1 }, false},
		{"1500 characters", func(b *Brief) { b.PlanPage = strings.Repeat("한", 1500) }, true},
		{"1501 characters", func(b *Brief) { b.PlanPage = strings.Repeat("한", 1501) }, false},
		{"repeated unfamiliar", func(b *Brief) { b.Unfamiliar = []string{"lib", "lib"} }, false},
		{"untrimmed unfamiliar", func(b *Brief) { b.Unfamiliar = []string{" lib"} }, false},
		{"blank unfamiliar", func(b *Brief) { b.Unfamiliar = []string{""} }, false},
		{"lesson", func(b *Brief) { b.Learned = []Lesson{{"lib", "note", "quote"}} }, true},
		{"unknown lesson item", func(b *Brief) { b.Learned = []Lesson{{"other", "note", "quote"}} }, false},
		{"no takeaway", func(b *Brief) { b.Learned = []Lesson{{"lib", " ", "quote"}} }, false},
		{"no quote", func(b *Brief) { b.Learned = []Lesson{{"lib", "note", ""}} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := Brief{Kind: Change, Goal: "Fix", ForWhom: "Reader", DoneWhen: []string{"Visible"}, Unfamiliar: []string{"lib"}, Scale: SmallChange}
			tc.edit(&b)
			if err := b.Validate(); (err == nil) != tc.ok {
				t.Fatalf("Validate() = %v, want valid %v", err, tc.ok)
			}
		})
	}
}

func TestBriefScale(t *testing.T) {
	for _, tc := range []struct {
		kind  Kind
		scale Scale
		ok    bool
	}{
		{Change, "", false}, {Change, SmallChange, true}, {Change, Feature, true}, {Change, NewProduct, true},
		{Change, "large", false}, {Change, "Feature", false},
		{Answer, "", true}, {Answer, Feature, false}, {Answer, SmallChange, false},
		{PlanOnly, "", false}, {PlanOnly, SmallChange, true}, {PlanOnly, NewProduct, true}, {PlanOnly, "large", false},
	} {
		b := Brief{Kind: tc.kind, Goal: "Fix", ForWhom: "Reader", DoneWhen: []string{"Visible"}, Scale: tc.scale}
		if tc.ok && (tc.scale == Feature || tc.scale == NewProduct) {
			b.Alternatives = alternativesFixture()
		}
		if err := b.Validate(); tc.ok && err != nil || !tc.ok && !errors.Is(err, errScale) {
			t.Errorf("%s/%q: Validate() = %v, want valid %v", tc.kind, tc.scale, err, tc.ok)
		}
	}
	var stored Brief
	if err := json.Unmarshal([]byte(`{"kind":"change","goal":"Fix","for_whom":"Reader","done_when":["Visible"],"files_estimate":1}`), &stored); err != nil || stored.Scale != "" || !errors.Is(stored.Validate(), errScale) {
		t.Fatalf("stored brief: %+v, %v", stored, err)
	}
	if data, err := json.Marshal(stored); err != nil || strings.Contains(string(data), `"scale"`) {
		t.Fatalf("unstated scale is written: %s, %v", data, err)
	}
}

func TestBriefScaleRevision(t *testing.T) {
	for _, tc := range []struct {
		before, after Scale
		ok            bool
	}{
		{"", "", true}, {"", SmallChange, true}, {"", NewProduct, true}, {SmallChange, Feature, true},
		{Feature, NewProduct, true}, {Feature, Feature, true},
		{Feature, SmallChange, false}, {NewProduct, Feature, false}, {NewProduct, SmallChange, false},
		{SmallChange, "", false}, {NewProduct, "", false},
	} {
		if err := (Brief{Kind: Change, Scale: tc.after}).CheckRevision(Brief{Kind: Change, Scale: tc.before}, nil, nil); (err == nil) != tc.ok {
			t.Errorf("%q -> %q: CheckRevision() = %v, want valid %v", tc.before, tc.after, err, tc.ok)
		}
	}
	plan := Brief{Kind: PlanOnly, Goal: "Plan", ForWhom: "Reader", DoneWhen: []string{"Planned"}, Scale: NewProduct,
		Alternatives: alternativesFixture()}
	work := plan
	work.Kind = Change
	if err := errors.Join(plan.Validate(), work.Validate(), work.CheckRevision(plan, nil, nil)); err != nil {
		t.Fatalf("plan then change keeping the scale: %v", err)
	}
}

func TestTodoReplacement(t *testing.T) {
	list := make([]Todo, 65)
	for i := range list {
		list[i] = Todo{strconv.Itoa(i), "Review", Pending}
	}
	for _, tc := range []struct {
		name string
		list []Todo
		ok   bool
	}{
		{"clear list", nil, true}, {"64 items", list[:64], true}, {"65 items", list, false},
		{"256 bytes", []Todo{{"1", strings.Repeat("é", 128), Doing}}, true},
		{"257 bytes", []Todo{{"1", strings.Repeat("é", 128) + "!", Pending}}, false},
		{"blank ID", []Todo{{" ", "Review", Done}}, false},
		{"same ID", []Todo{list[0], list[0]}, false},
		{"blank title", []Todo{{"1", "\t", Dropped}}, false},
		{"unknown status", []Todo{{"1", "Review", "finished"}}, false},
		{"two doing", []Todo{{"1", "Start", Doing}, {"2", "Check", Doing}}, false},
		{"all statuses", []Todo{list[0], {"1", "Start", Doing}, {"2", "Show", Done}, {"3", "Skip", Dropped}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateTodos(tc.list); (err == nil) != tc.ok {
				t.Fatalf("ValidateTodos() = %v, want valid %v", err, tc.ok)
			}
		})
	}
}

func TestBriefChoiceRecords(t *testing.T) {
	change := Brief{Kind: Change, Goal: "List", GoalID: "visits", ForWhom: "Visitors", DoneWhen: []string{"Ready"}, FinishIDs: []string{"ready"}, Scale: SmallChange}
	if got := Decide(Inputs{Brief: change, EmptyFolder: true, CanAsk: true}); got.NeedsInterview {
		t.Fatalf("settled new build needs interview: %+v", got)
	}
	for _, tc := range []struct {
		name string
		edit func(*Brief)
		ok   bool
	}{
		{"valid", func(*Brief) {}, true},
		{"scope", func(b *Brief) { b.Choices[0].Class = "scope" }, true},
		{"missing-details", func(b *Brief) { b.Choices = nil }, false},
		{"technical", func(b *Brief) { b.Choices[0].Class = "technical" }, false},
		{"known", func(b *Brief) { b.Choices[0].Provenance = "request" }, false},
		{"missing-recommendation", func(b *Brief) { b.Choices[0].Recommended = "" }, false},
		{"duplicate-id", func(b *Brief) { b.Choices = append(b.Choices, b.Choices[0]) }, false},
		{"unbound-outcome", func(b *Brief) { b.FinishIDs = nil }, false},
		{"escapes-workspace", func(b *Brief) { b.Choices[0].Paths = []string{"../data"} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := change
			b.OpenChoices = []string{"storage"}
			b.Choices = []Choice{{ID: "storage", Class: "use", Provenance: "unresolved", Reason: "Sharing changes access.",
				Recommended: "local", Paths: []string{"entries"}}}
			tc.edit(&b)
			if err := b.Validate(); (err == nil) != tc.ok {
				t.Fatalf("valid=%v: %v", tc.ok, err)
			}
		})
	}
}
