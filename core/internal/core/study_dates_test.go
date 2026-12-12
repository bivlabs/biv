package core

import (
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/research"
)

func TestStudyReferencesCarryTheStatedDate(t *testing.T) {
	dir := t.TempDir()
	e, lead := helperLead(t, dir, looprules.NewProduct, 0)
	members := helperMembers(lead.run.Request, 1)
	if err := helperLendReadsLocked(e, lead.run, members); err != nil {
		t.Fatal(err)
	}
	helper := helperJournal(t, dir, Run{ID: "helper", ParentRunID: "lead", State: Completed, Request: members[0]})
	e.runs["helper"] = &activeRun{journal: helper}
	const own, shared, plain = "https://cups.example/own", "https://cups.example/shared", "https://cups.example/plain"
	read := func(j *journal, id, address, date string) {
		t.Helper()
		pub := research.Publication{Title: "Cups", Date: date, DateKind: "undated"}
		if date != "" {
			pub.DateKind = "published"
		}
		if err := j.append(Event{Kind: "research_read", ResearchRead: &ResearchRead{ResultSequence: 1, ToolCallID: id, Tool: "read_source", URLs: []string{address}},
			ResearchSummary: &ResearchSummary{Count: 1, Hosts: []string{"cups.example"}, Publication: &pub}}); err != nil {
			t.Fatal(err)
		}
	}
	read(lead, "own", own, "2026-11-02")
	read(lead, "plain", plain, "")
	read(helper, "shared", shared, "2026-10-01")
	if err := helperShareReadsLocked(e, lead, lead.run, "helper"); err != nil {
		t.Fatal(err)
	}
	brief := func(ownDate, sharedDate, plainDate string) Event {
		b := looprules.Brief{Kind: looprules.Change, Goal: "Build", ForWhom: "owner", DoneWhen: []string{"tested"},
			Scale: looprules.NewProduct, PlanPage: "Build and check.", Study: &looprules.Study{
				Design: looprules.StudyDesign{Choice: "One page shop", Why: "Few cups"},
				References: []looprules.StudyReference{{Title: "Own", URL: own, Date: ownDate},
					{Title: "Shared", URL: shared, Date: sharedDate}, {Title: "Plain", URL: plain, Date: plainDate}}}}
		for _, source := range []string{own, shared, plain} {
			b.Study.Cases = append(b.Study.Cases, looprules.StudyCase{Name: "Shop", Takeaway: "sells cups", Source: source})
		}
		return Event{Kind: "brief", Brief: &b}
	}
	for _, tc := range []struct {
		name               string
		own, shared, plain string
		ok                 bool
	}{
		{"the stated dates", "2026-11-02", "2026-10-01", "", true},
		{"an undated page given a date", "2026-11-02", "2026-10-01", "2026-09-09", true},
		{"own page left undated", "", "2026-10-01", "", false},
		{"own page misdated", "2026-11-03", "2026-10-01", "", false},
		{"shared page left undated", "2026-11-02", "", "", false},
	} {
		if err := checkLoopEvent(lead, brief(tc.own, tc.shared, tc.plain)); (err == nil) != tc.ok {
			t.Errorf("%s: checkLoopEvent() = %v, want valid %v", tc.name, err, tc.ok)
		}
	}
}
