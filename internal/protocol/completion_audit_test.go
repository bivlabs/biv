package protocol

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestAuditCountsSayEachKindInItsPlace(t *testing.T) {
	f := func(kind string) AuditFinding { return AuditFinding{Kind: kind, Text: "t", Reason: "r"} }
	for _, tc := range []struct {
		findings []AuditFinding
		want     []string
	}{
		{nil, nil},
		{[]AuditFinding{f("placeholder")}, []string{"1 new TODO"}},
		{[]AuditFinding{f("skipped_test"), f("placeholder"), f("unbacked_claim"), f("placeholder")}, []string{"1 unbacked claim", "2 new TODOs", "1 skipped test"}},
		{[]AuditFinding{f("future_kind"), f("skipped_test"), f("skipped_test"), f("unbacked_claim"), f("unbacked_claim"), f("another_kind")},
			[]string{"2 unbacked claims", "2 skipped tests", "2 other findings"}},
		{[]AuditFinding{f("future_kind")}, []string{"1 other finding"}},
	} {
		if got := AuditCounts(tc.findings); !slices.Equal(got, tc.want) {
			t.Errorf("%v: got %q, want %q", tc.findings, got, tc.want)
		}
	}
}

func TestAFindingSaysWhereItIs(t *testing.T) {
	for _, tc := range []struct {
		f    AuditFinding
		want string
	}{
		{AuditFinding{Kind: "placeholder", File: "notes.txt", Line: 2}, "notes.txt:2"},
		{AuditFinding{Kind: "unbacked_claim", Claim: "test"}, "final answer"},
		{AuditFinding{Kind: "placeholder", File: "notes.txt"}, "notes.txt"},
	} {
		if got := tc.f.Where(); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.f, got, tc.want)
		}
	}
}

func TestDecodeCompletionAuditReadsTheEnginesRecord(t *testing.T) {
	event := func(line string) Event {
		t.Helper()
		var e Event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		return e
	}
	sample := `{"sequence":59,"run_id":"4PI26NWGWFZWVCZR5KPJIK6MXE","kind":"completion_audit","time":"2026-11-20T12:28:12.65601Z",` +
		`"audit":{"findings":[{"kind":"placeholder","file":"notes.txt","line":2,"text":"TODO: finish this","reason":"adds a TODO, FIXME or XXX marker"}]}}`
	a, err := DecodeCompletionAudit(event(sample))
	if err != nil || len(a.Findings) != 1 || a.Findings[0].Where() != "notes.txt:2" || a.Findings[0].Text != "TODO: finish this" {
		t.Fatalf("the engine's record was not read: %+v %v", a, err)
	}
	clean, err := DecodeCompletionAudit(event(`{"sequence":1,"run_id":"R1","kind":"completion_audit","audit":{"findings":[],"problems":["read run journal: gone"]}}`))
	if err != nil || len(clean.Findings) != 0 || len(clean.Problems) != 1 {
		t.Fatalf("a clean audit with a problem was not read: %+v %v", clean, err)
	}
	for _, bad := range []string{
		`{"sequence":1,"run_id":"R1","kind":"completion_audit"}`,
		`{"sequence":1,"run_id":"R1","kind":"completion_audit","audit":{"findings":[{"text":"no kind","reason":"r"}]}}`,
		`{"sequence":1,"run_id":"R1","kind":"completion_audit","audit":{"findings":[{"kind":"placeholder","file":"a","line":-1,"text":"t","reason":"r"}]}}`,
		`{"sequence":1,"run_id":"R1","kind":"usage","audit":{"findings":[]}}`,
	} {
		if _, err := DecodeCompletionAudit(event(bad)); !errors.Is(err, ErrProtocol) {
			t.Errorf("an invalid record was read: %s: %v", bad, err)
		}
	}
}

func TestAnAuditRefusalKeepsItsFindingsWholeInsideAGoalExcerpt(t *testing.T) {
	findings := []AuditFinding{
		{Kind: "unbacked_claim", Claim: "test", Text: "All tests pass <now> & \"done\".", Reason: "claims tests pass, but no test command passed in this run", RunID: "R1"},
		{Kind: "placeholder", File: "notes.txt", Line: 2, Text: "TODO: finish this.", Reason: "adds a TODO, FIXME or XXX marker", RunID: "R2"},
	}
	prompt := "Original intent:\nAdd the date.\nFailure:\n" + AuditRefusal(findings) + "\nSay what you change."
	got, more, ok := AuditRefusalIn(prompt)
	if !ok || more != 0 || !reflect.DeepEqual(got, findings) {
		t.Fatalf("the findings did not come back: %+v %d %t", got, more, ok)
	}
	long := make([]AuditFinding, 64)
	for i := range long {
		long[i] = AuditFinding{Kind: "placeholder", File: "a.go", Line: i + 1, Text: strings.Repeat("x", 400), Reason: "adds a TODO, FIXME or XXX marker"}
	}
	refusal := AuditRefusal(long)
	got, more, ok = AuditRefusalIn(refusal)
	if !ok || len(refusal) > 12<<10 || more == 0 || len(got)+more != len(long) || !reflect.DeepEqual(got, long[:len(got)]) {
		t.Fatalf("the cap did not keep whole findings and count the rest: %d bytes, %d kept, %d more", len(refusal), len(got), more)
	}
	if _, _, ok := AuditRefusalIn("Failure:\ncheck go test failed"); ok {
		t.Fatal("a prompt without the header carried findings")
	}
}
