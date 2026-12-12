package looprules

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func referenceBrief(choices ...Choice) Brief {
	b := studyBrief()
	b.GoalID, b.FinishIDs, b.Choices = "board", []string{"built"}, choices
	return b
}

func referenceTaste(provenance, reference string) Choice {
	return Choice{ID: "palette", Class: "taste", Provenance: provenance, Reason: "Calm colors", Reference: reference}
}

func TestBriefTasteReference(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Brief)
		ok   bool
	}{
		{"biv default without reference", func(*Brief) {}, false},
		{"from files without reference", func(b *Brief) { b.Choices[0].Provenance = "files" }, false},
		{"study reference", func(b *Brief) { b.Choices[0].Reference = studyURL }, true},
		{"study reference as read", func(b *Brief) { b.Choices[0].Reference = studyURL + "/#colors" }, true},
		{"page outside the study", func(b *Brief) { b.Choices[0].Reference = "https://example.com/other" }, false},
		{"page on a small change", func(b *Brief) {
			b.Scale, b.Study, b.Alternatives, b.Choices[0].Reference = SmallChange, nil, nil, studyURL
		}, false},
		{"workspace file", func(b *Brief) { b.Choices[0].Reference = "styles/site.css" }, true},
		{"file on a small change", func(b *Brief) {
			b.Scale, b.Study, b.Alternatives, b.Choices[0].Reference = SmallChange, nil, nil, "site.css"
		}, true},
		{"path 2048", func(b *Brief) { b.Choices[0].Reference = strings.Repeat("a", 2048) }, true},
		{"path 2049", func(b *Brief) { b.Choices[0].Reference = strings.Repeat("a", 2049) }, false},
		{"parent path", func(b *Brief) { b.Choices[0].Reference = "../site.css" }, false},
		{"inner parent", func(b *Brief) { b.Choices[0].Reference = "styles/../site.css" }, false},
		{"absolute path", func(b *Brief) { b.Choices[0].Reference = "/styles/site.css" }, false},
		{"whole workspace", func(b *Brief) { b.Choices[0].Reference = "." }, false},
		{"person's words", func(b *Brief) { b.Choices[0].Provenance = "request" }, true},
		{"person's memory", func(b *Brief) { b.Choices[0].Provenance = "memory" }, true},
		{"still to ask", func(b *Brief) {
			b.OpenChoices = []string{"palette"}
			b.Choices[0].Provenance, b.Choices[0].Recommended, b.Choices[0].Paths = "unresolved", "calm", []string{"styles"}
		}, true},
		{"technical default", func(b *Brief) { b.Choices[0].Class = "technical" }, true},
		{"technical with a bad reference", func(b *Brief) { b.Choices[0].Class, b.Choices[0].Reference = "technical", "../x" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := referenceBrief(referenceTaste("technical_default", ""))
			tc.edit(&b)
			err := b.Validate()
			if tc.ok && err != nil || !tc.ok && !errors.Is(err, errTasteReference) {
				t.Fatalf("Validate() = %v, want valid %v", err, tc.ok)
			}
		})
	}
}

func TestBriefReferencesSeen(t *testing.T) {
	b := referenceBrief(referenceTaste("technical_default", studyURL),
		Choice{ID: "layout", Class: "taste", Provenance: "files", Reason: "Matches the site", Reference: "styles/site.css"})
	if err := b.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		read  []string
		files map[string]bool
		ok    bool
	}{
		{"page read and file present", []string{studyURL + "/"}, map[string]bool{"styles/site.css": true}, true},
		{"nothing read", nil, map[string]bool{"styles/site.css": true}, false},
		{"another page read", []string{"https://example.com/1"}, map[string]bool{"styles/site.css": true}, false},
		{"file missing", []string{studyURL}, map[string]bool{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := b.CheckReferences(func(p string) bool { return tc.files[p] }, tc.read)
			if tc.ok && err != nil || !tc.ok && !errors.Is(err, errTasteReference) {
				t.Fatalf("CheckReferences() = %v, want valid %v", err, tc.ok)
			}
		})
	}
	own := referenceBrief(referenceTaste("request", ""))
	if err := own.CheckReferences(func(string) bool { t.Fatal("looked up a choice without a reference"); return false }, nil); err != nil {
		t.Fatal(err)
	}
}

func TestBriefChoiceWithoutReferenceField(t *testing.T) {
	var c Choice
	if err := json.Unmarshal([]byte(`{"choice_id":"palette","class":"taste","provenance":"request","reason":"Blue"}`), &c); err != nil {
		t.Fatal(err)
	}
	if err := referenceBrief(c).Validate(); err != nil || c.Reference != "" {
		t.Fatalf("stored choice: %+v, %v", c, err)
	}
	if data, err := json.Marshal(c); err != nil || strings.Contains(string(data), `"reference"`) {
		t.Fatalf("empty reference written: %s, %v", data, err)
	}
}
