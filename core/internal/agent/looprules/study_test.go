package looprules

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	studyURL    = "https://example.com/0"
	studySecond = "https://example.org/second"
)

func studyRefs(n int) []StudyReference {
	refs := make([]StudyReference, n)
	for i := range refs {
		refs[i] = StudyReference{Title: "Guide", URL: "https://example.com/" + strconv.Itoa(i)}
	}
	return refs
}

func studyCases(n int) []StudyCase {
	cases := make([]StudyCase, n)
	for i := range cases {
		cases[i] = StudyCase{Name: "Board " + strconv.Itoa(i), Takeaway: "Columns", Source: studyURL}
	}
	return cases
}

func studyBrief() Brief {
	return Brief{Kind: Change, Goal: "Build", ForWhom: "Reader", DoneWhen: []string{"Built"}, Scale: Feature,
		Study: &Study{Cases: studyCases(1), Design: StudyDesign{Choice: "One page", Why: "Small"},
			References: []StudyReference{{Title: "Guide", URL: studyURL, Date: "2026-11-30"}}},
		Alternatives: alternativesFixture()}
}

func TestBriefStudy(t *testing.T) {
	han := func(n int) string { return strings.Repeat("한", n) }
	long := "https://example.com/" + strings.Repeat("a", 2048-len("https://example.com/"))
	for _, tc := range []struct {
		name string
		edit func(*Brief)
		ok   bool
	}{
		{"feature change", func(*Brief) {}, true},
		{"feature plan", func(b *Brief) { b.Kind = PlanOnly }, true},
		{"new product plan", func(b *Brief) { b.Kind, b.Scale, b.Study.Cases = PlanOnly, NewProduct, studyCases(3) }, true},
		{"small change", func(b *Brief) { b.Scale = SmallChange }, false},
		{"answer", func(b *Brief) { b.Kind, b.Scale = Answer, "" }, false},
		{"new product two cases", func(b *Brief) { b.Scale, b.Study.Cases = NewProduct, studyCases(2) }, false},
		{"new product three cases", func(b *Brief) { b.Scale, b.Study.Cases = NewProduct, studyCases(3) }, true},
		{"no cases", func(b *Brief) { b.Study.Cases = nil }, false},
		{"six cases", func(b *Brief) { b.Study.Cases = studyCases(6) }, true},
		{"seven cases", func(b *Brief) { b.Study.Cases = studyCases(7) }, false},
		{"no references", func(b *Brief) { b.Study.References = nil }, false},
		{"twelve references", func(b *Brief) { b.Study.References = studyRefs(12) }, true},
		{"thirteen references", func(b *Brief) { b.Study.References = studyRefs(13) }, false},
		{"name 80", func(b *Brief) { b.Study.Cases[0].Name = han(80) }, true},
		{"name 81", func(b *Brief) { b.Study.Cases[0].Name = han(81) }, false},
		{"blank name", func(b *Brief) { b.Study.Cases[0].Name = " " }, false},
		{"takeaway 240", func(b *Brief) { b.Study.Cases[0].Takeaway = han(240) }, true},
		{"takeaway 241", func(b *Brief) { b.Study.Cases[0].Takeaway = han(241) }, false},
		{"blank takeaway", func(b *Brief) { b.Study.Cases[0].Takeaway = "" }, false},
		{"source not a reference", func(b *Brief) { b.Study.Cases[0].Source = "https://example.com/other" }, false},
		{"choice 240", func(b *Brief) { b.Study.Design.Choice = han(240) }, true},
		{"choice 241", func(b *Brief) { b.Study.Design.Choice = han(241) }, false},
		{"blank choice", func(b *Brief) { b.Study.Design.Choice = "\t" }, false},
		{"why 400", func(b *Brief) { b.Study.Design.Why = han(400) }, true},
		{"why 401", func(b *Brief) { b.Study.Design.Why = han(401) }, false},
		{"blank why", func(b *Brief) { b.Study.Design.Why = "" }, false},
		{"three rejected", func(b *Brief) { b.Study.Design.Rejected = []string{"a", "b", han(160)} }, true},
		{"four rejected", func(b *Brief) { b.Study.Design.Rejected = []string{"a", "b", "c", "d"} }, false},
		{"rejected 161", func(b *Brief) { b.Study.Design.Rejected = []string{han(161)} }, false},
		{"blank rejected", func(b *Brief) { b.Study.Design.Rejected = []string{" "} }, false},
		{"title 160", func(b *Brief) { b.Study.References[0].Title = han(160) }, true},
		{"title 161", func(b *Brief) { b.Study.References[0].Title = han(161) }, false},
		{"blank title", func(b *Brief) { b.Study.References[0].Title = "" }, false},
		{"url 2048", func(b *Brief) { b.Study.References[0].URL, b.Study.Cases[0].Source = long, long }, true},
		{"url 2049", func(b *Brief) { b.Study.References[0].URL, b.Study.Cases[0].Source = long+"a", long+"a" }, false},
		{"http url", func(b *Brief) {
			b.Study.References[0].URL, b.Study.Cases[0].Source = "http://example.com", "http://example.com"
		}, true},
		{"ftp url", func(b *Brief) {
			b.Study.References[0].URL, b.Study.Cases[0].Source = "ftp://example.com", "ftp://example.com"
		}, false},
		{"url without host", func(b *Brief) { b.Study.References[0].URL, b.Study.Cases[0].Source = "https://", "https://" }, false},
		{"duplicate reference", func(b *Brief) { b.Study.References = append(b.Study.References, b.Study.References[0]) }, false},
		{"no date", func(b *Brief) { b.Study.References[0].Date = "" }, true},
		{"leap day", func(b *Brief) { b.Study.References[0].Date = "2024-02-29" }, true},
		{"impossible leap day", func(b *Brief) { b.Study.References[0].Date = "2023-02-29" }, false},
		{"month 13", func(b *Brief) { b.Study.References[0].Date = "2026-13-01" }, false},
		{"unpadded month", func(b *Brief) { b.Study.References[0].Date = "2026-1-02" }, false},
		{"other form", func(b *Brief) { b.Study.References[0].Date = "30 Nov 2026" }, false},
		{"departs", func(b *Brief) { b.Study.Cases[0].Departs = &StudyDeparture{What: han(80), Why: han(160)} }, true},
		{"departs without why", func(b *Brief) { b.Study.Cases[0].Departs = &StudyDeparture{What: "One list"} }, false},
		{"departs without what", func(b *Brief) { b.Study.Cases[0].Departs = &StudyDeparture{Why: "Phones are narrow"} }, false},
		{"departs blank why", func(b *Brief) { b.Study.Cases[0].Departs = &StudyDeparture{What: "One list", Why: " "} }, false},
		{"departs what 81", func(b *Brief) { b.Study.Cases[0].Departs = &StudyDeparture{What: han(81), Why: "Narrow"} }, false},
		{"departs why 161", func(b *Brief) { b.Study.Cases[0].Departs = &StudyDeparture{What: "One list", Why: han(161)} }, false},
		{"departs why on two lines", func(b *Brief) {
			b.Study.Cases[0].Departs = &StudyDeparture{What: "One list", Why: "Phones\nare narrow"}
		}, false},
		{"departs what with a tab", func(b *Brief) { b.Study.Cases[0].Departs = &StudyDeparture{What: "One\tlist", Why: "Narrow"} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := studyBrief()
			tc.edit(&b)
			err := b.Validate()
			if tc.ok && err != nil || !tc.ok && !errors.Is(err, errStudy) {
				t.Fatalf("Validate() = %v, want valid %v", err, tc.ok)
			}
		})
	}
	noScale := studyBrief()
	noScale.Scale = ""
	if err := noScale.Validate(); !errors.Is(err, errScale) {
		t.Fatalf("no scale: Validate() = %v", err)
	}
}

func TestBriefStudyJSON(t *testing.T) {
	var b Brief
	raw := `{"kind":"change","goal":"Build","for_whom":"Reader","done_when":["Built"],"files_estimate":2,"scale":"feature",
		"study":{"cases":[{"name":"Board","takeaway":"Columns","source":"https://example.com/0"}],
		"design":{"choice":"One page","why":"Small","rejected":["Tabs"]},
		"references":[{"title":"Guide","url":"https://example.com/0","date":"2026-11-30"}]},
		"alternatives":{"options":[{"id":"page","approach":"One page","trade_off":"Quick"},{"id":"tabs","approach":"Tabs","trade_off":"Busier"}],
		"recommended":"page","why":"Small","by":"biv"}}`
	if err := json.Unmarshal([]byte(raw), &b); err != nil || b.Validate() != nil {
		t.Fatalf("decode: %+v, %v", b, err)
	}
	s := b.Study
	if s.Cases[0] != (StudyCase{Name: "Board", Takeaway: "Columns", Source: studyURL}) || s.Design.Choice != "One page" || s.Design.Why != "Small" ||
		len(s.Design.Rejected) != 1 || s.References[0] != (StudyReference{"Guide", studyURL, "2026-11-30"}) {
		t.Fatalf("decoded study: %+v", s)
	}
	b.Study = nil
	if data, err := json.Marshal(b); err != nil || strings.Contains(string(data), `"study"`) {
		t.Fatalf("absent study is written: %s, %v", data, err)
	}
}

func TestStudyDepartureJSON(t *testing.T) {
	const follows = `{"kind":"change","goal":"Build","for_whom":"Reader","done_when":["Built"],"files_estimate":2,"scale":"feature",` +
		`"study":{"cases":[{"name":"Board","takeaway":"Columns","source":"https://example.com/0"}],` +
		`"design":{"choice":"One page","why":"Small"},"references":[{"title":"Guide","url":"https://example.com/0","date":"2026-11-30"}]},` +
		`"alternatives":{"options":[{"id":"page","approach":"One page","trade_off":"Quick"},{"id":"tabs","approach":"Tabs","trade_off":"Busier"}],` +
		`"recommended":"page","why":"Small","by":"biv"}}`
	departs := strings.Replace(follows, `"source":"https://example.com/0"}`,
		`"source":"https://example.com/0","departs":{"what":"One list","why":"Phones are narrow"}}`, 1)
	for _, raw := range []string{follows, departs} {
		var b Brief
		if err := json.Unmarshal([]byte(raw), &b); err != nil || b.Validate() != nil {
			t.Fatalf("decode %s: %v, %v", raw, err, b.Validate())
		}
		if data, err := json.Marshal(b); err != nil || string(data) != raw {
			t.Fatalf("encoded %s, %v\nwant %s", data, err, raw)
		}
		if got := b.Study.Cases[0].Departs; (raw == departs) != (got != nil) || got != nil && *got != (StudyDeparture{What: "One list", Why: "Phones are narrow"}) {
			t.Fatalf("departure %+v", got)
		}
	}
	small := studyBrief()
	small.Scale, small.Study, small.Alternatives = SmallChange, nil, nil
	if err := small.Validate(); err != nil || Decide(Inputs{Brief: small, ReadBudget: 8}).NeedsStudy {
		t.Fatalf("small change without a study: %v", err)
	}
	small.Study = studyBrief().Study
	small.Study.Cases[0].Departs = &StudyDeparture{What: "One list", Why: "Phones are narrow"}
	if err := small.Validate(); !errors.Is(err, errStudy) {
		t.Fatalf("small change carrying a departure: %v", err)
	}
}

func TestBriefStudyRevision(t *testing.T) {
	plain := studyBrief()
	plain.Study = nil
	revised := studyBrief()
	revised.Study.Cases[0].Takeaway = "Avoid modals"
	revised.Study.Design.Why = "Fewer files"
	revised.Study.References = append(revised.Study.References, StudyReference{Title: "Notes", URL: "https://example.org/notes"})
	for _, tc := range []struct {
		name            string
		previous, after Brief
		ok              bool
	}{
		{"none kept none", plain, plain, true},
		{"added", plain, studyBrief(), true},
		{"kept", studyBrief(), studyBrief(), true},
		{"revised", studyBrief(), revised, true},
		{"dropped", studyBrief(), plain, false},
	} {
		err := tc.after.CheckRevision(tc.previous, nil, nil)
		if tc.ok && err != nil || !tc.ok && !errors.Is(err, errStudy) {
			t.Errorf("%s: CheckRevision() = %v, want valid %v", tc.name, err, tc.ok)
		}
	}
}

func TestStudyBeforeFirstChange(t *testing.T) {
	fresh := map[string]time.Duration{"topic": 0}
	for _, tc := range []struct {
		name        string
		edit        func(*Inputs)
		read, study bool
		unread      []string
	}{
		{"feature after a read", func(*Inputs) {}, false, true, nil},
		{"feature before a read", func(in *Inputs) { in.SourceRead = false }, true, true, nil},
		{"new product", func(in *Inputs) { in.Brief.Scale = NewProduct }, false, true, nil},
		{"small change", func(in *Inputs) { in.Brief.Scale = SmallChange }, false, false, nil},
		{"unstated scale", func(in *Inputs) { in.Brief.Scale = ""; in.Brief.FilesEstimate = 3 }, false, false, nil},
		{"answer", func(in *Inputs) { in.Brief.Kind = Answer }, false, false, nil},
		{"plan only", func(in *Inputs) { in.Brief.Kind = PlanOnly }, false, false, nil},
		{"near limit", func(in *Inputs) { in.SourceRead, in.ReadBudget = false, 0 }, false, false, nil},
		{"no research tool", func(in *Inputs) { in.SourceRead, in.ResearchUnavailable = false, true }, false, false, nil},
		{"failed research", func(in *Inputs) { in.SourceRead, in.ConsecutiveResearchFailures = false, 3 }, false, false, nil},
		{"fresh lessons", func(in *Inputs) {
			in.SourceRead, in.Brief.Unfamiliar, in.LessonAges = false, []string{"topic"}, fresh
		}, false, false, nil},
		{"study of read pages", func(in *Inputs) { in.Brief = studyBrief() }, false, false, nil},
		{"study cites unread pages", func(in *Inputs) {
			in.Brief = studyBrief()
			in.Brief.Study.References = append(in.Brief.Study.References,
				StudyReference{Title: "Two", URL: "https://example.com/2"}, StudyReference{Title: "One", URL: "https://example.com/1"})
		}, false, false, []string{"https://example.com/2", "https://example.com/1"}},
		{"slash, fragment and host case", func(in *Inputs) {
			in.Brief = studyBrief()
			in.Brief.Study.References = []StudyReference{{Title: "Guide", URL: "https://EXAMPLE.com/0/#part"},
				{Title: "Docs", URL: "https://example.com/docs"}, {Title: "Home", URL: "https://example.com"}}
			in.Brief.Study.Cases[0].Source = "https://EXAMPLE.com/0/#part"
			in.ReadSources = []string{"https://example.com/0", "https://example.com/docs/", "https://example.com/"}
		}, false, false, nil},
		{"unread study under a waiver", func(in *Inputs) {
			in.Brief, in.SourceRead, in.ReadSources, in.ResearchUnavailable = studyBrief(), false, nil, true
		}, false, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := studyBrief()
			b.Study = nil
			in := Inputs{Brief: b, ReadBudget: 8, SourceRead: true, ReadSources: []string{studyURL, studySecond}}
			tc.edit(&in)
			got := Decide(in)
			if got.NeedsRead != tc.read || got.NeedsStudy != tc.study || !slices.Equal(got.StudyUnread, tc.unread) {
				t.Fatalf("got %+v, want read %t study %t unread %v", got, tc.read, tc.study, tc.unread)
			}
		})
	}
	data, err := json.Marshal(Decide(Inputs{Brief: Brief{Kind: Change, FilesEstimate: 3}, ReadBudget: 8}))
	if err != nil || strings.Contains(string(data), "needs_study") || strings.Contains(string(data), "study_unread") {
		t.Fatalf("requirements %s, %v", data, err)
	}
}

func TestStudyDatesFollowThePage(t *testing.T) {
	stated := map[string]string{"https://EXAMPLE.com/0/#part": "2026-11-30"}
	for _, tc := range []struct {
		name      string
		date      string
		published map[string]string
		ok        bool
	}{
		{"the stated date", "2026-11-30", stated, true},
		{"left out", "", stated, false},
		{"another date", "2026-11-29", stated, false},
		{"page states none, undated", "", nil, true},
		{"page states none, dated", "2026-01-01", map[string]string{"https://example.com/other": "2026-01-01"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := studyBrief()
			b.Study.References[0].Date = tc.date
			if err := CheckStudyDates(b, tc.published); tc.ok && err != nil || !tc.ok && !errors.Is(err, errStudy) {
				t.Fatalf("CheckStudyDates() = %v, want valid %v", err, tc.ok)
			}
		})
	}
}

func TestStudyRestsOnTwoPages(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(*Inputs)
		read  bool
		study bool
	}{
		{"one page, lookups left", func(*Inputs) {}, true, false},
		{"two pages", func(in *Inputs) { in.ReadSources = append(in.ReadSources, studySecond) }, false, false},
		{"one page read twice", func(in *Inputs) { in.ReadSources = append(in.ReadSources, studyURL+"/#top") }, true, false},
		{"one page, lookups spent", func(in *Inputs) { in.LookupsUsed = 2 }, false, false},
		{"one page, a lookup pending", func(in *Inputs) { in.LookupsUsed, in.LookupsPending = 2, 1 }, true, false},
		{"one page, no study yet, lookups spent", func(in *Inputs) { in.LookupsUsed, in.Brief.Study = 2, nil }, false, true},
		{"new product, one page", func(in *Inputs) {
			in.Brief.Scale, in.Brief.Study.Cases = NewProduct, studyCases(3)
		}, true, false},
		{"small change, one page", func(in *Inputs) { in.Brief.Scale, in.Brief.Study, in.Brief.Alternatives = SmallChange, nil, nil }, false, false},
		{"no research tool", func(in *Inputs) { in.ResearchUnavailable, in.SourceRead, in.ReadSources = true, false, nil }, false, false},
		{"one page, then no research tool", func(in *Inputs) { in.ResearchUnavailable = true }, false, false},
		{"one page, then two failed lookups", func(in *Inputs) { in.ConsecutiveResearchFailures = 2 }, true, false},
		{"one page, then three failed lookups", func(in *Inputs) { in.ConsecutiveResearchFailures = 3 }, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := Inputs{Brief: studyBrief(), ReadBudget: 8, SourceRead: true, ReadSources: []string{studyURL}, LookupsUsed: 1}
			tc.edit(&in)
			got := Decide(in)
			if got.NeedsRead != tc.read || got.NeedsStudy != tc.study || len(got.StudyUnread) != 0 {
				t.Fatalf("got %+v, want read %t study %t", got, tc.read, tc.study)
			}
		})
	}
}
