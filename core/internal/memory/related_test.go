package memory_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
)

func typedEntry(scope, kind, typ, name, content, quote string, revision uint64) memory.Entry {
	key := memory.Key{Scope: scope, ID: name}
	if scope == "workspace" {
		key.Workspace = "/work"
	}
	return memory.Entry{Key: key, Revision: revision, Content: content,
		UpdatedAt: time.Date(2026, 11, 1, 0, 0, int(revision), 0, time.UTC),
		Metadata: &memory.Metadata{V: memory.TypedVersion, Type: typ, Kind: kind, State: "active",
			Sources: []memory.Source{{Quote: quote, Speaker: "owner"}}}}
}

func names(entries []memory.Entry) []string {
	var out []string
	for _, entry := range entries {
		out = append(out, entry.ID)
	}
	return out
}

func reason(excluded []memory.Exclusion, id string) string {
	for _, exclusion := range excluded {
		if exclusion.ID == id {
			return exclusion.Reason
		}
	}
	return ""
}

func TestRelatedRecallRanksDeterministically(t *testing.T) {
	entries := []memory.Entry{
		typedEntry("workspace", "explicit", "decision", "decision-deploy", "Deploys use make release.", "", 5),
		typedEntry("workspace", "observed", "fact", "fact-deploy-command", "The deploy command is make release.", "", 3),
		typedEntry("workspace", "explicit", "lesson", "lesson-release-notes", "Release notes go in CHANGELOG.", "", 4),
		typedEntry("workspace", "explicit", "fact", "fact-deploy-tag", "Deploy needs a release tag.", "", 2),
		typedEntry("user", "explicit", "decision", "decision-owner-deploy", "Deploy on weekdays with a release check.", "", 9),
		typedEntry("workspace", "observed", "fact", "fact-tests", "Tests use the standard library.", "", 6),
		typedEntry("workspace", "inferred", "lesson", "lesson-deploy-retry", "Deploy retries help a release.", "", 7),
	}
	want := []string{"fact-deploy-command", "decision-deploy", "fact-deploy-tag", "decision-owner-deploy", "lesson-release-notes"}
	for round := range 3 {
		input := slices.Clone(entries)
		if round == 1 {
			slices.Reverse(input)
		}
		got, err := memory.RelatedRecall(input, "deploy release command", nil)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(names(got.Entries), want) {
			t.Fatalf("round %d ranked %v, want %v", round, names(got.Entries), want)
		}
		if reason(got.Excluded, "fact-tests") != "not_matched" || reason(got.Excluded, "lesson-deploy-retry") != "presumed" {
			t.Fatalf("exclusions: %+v", got.Excluded)
		}
		if s := got.Selection; s.Strategy != memory.RelatedStrategy || s.Limit != memory.RelatedEntries ||
			s.ByteLimit != memory.RelatedBytes || s.Query != "deploy release command" {
			t.Fatalf("selection: %+v", s)
		}
	}
	none, err := memory.RelatedRecall(entries, "unrelated words", nil)
	if err != nil || len(none.Entries) != 0 {
		t.Fatalf("an unmatched task loaded records: %v %v", names(none.Entries), err)
	}
}

func TestRelatedRecallKoreanTaskMatchesTheOwnersQuote(t *testing.T) {
	if got := memory.RecallTerms("배포 어케 해"); !slices.Equal(got, []string{"배포"}) {
		t.Fatalf("terms %v", got)
	}
	decision := typedEntry("workspace", "explicit", "decision", "decision-deploy", "Deploys use make release.", "배포는 이제 make release야", 1)
	got, err := memory.RelatedRecall([]memory.Entry{decision}, "배포 어케 해", nil)
	if err != nil || !slices.Equal(names(got.Entries), []string{"decision-deploy"}) {
		t.Fatalf("a Korean task missed the owner's words: %v %v", names(got.Entries), err)
	}
}

func TestRelatedRecallBudgetsAndNamedRecords(t *testing.T) {
	var entries []memory.Entry
	for i := range 20 {
		entries = append(entries, typedEntry("workspace", "explicit", "fact", fmt.Sprintf("fact-deploy-%02d", i),
			fmt.Sprintf("Deploy step %d runs.", i), "", uint64(i+1)))
	}
	briefed := typedEntry("workspace", "observed", "lesson", "lesson-cgo", "Tests need CGO_ENABLED=0.", "", 30)
	entries = append(entries, briefed)
	got, err := memory.RelatedRecall(entries, "deploy", []memory.Key{briefed.Key})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Entries) != memory.RelatedEntries || got.Entries[0].ID != "lesson-cgo" || got.Selection.Named != 1 {
		t.Fatalf("loaded %v (named %d)", names(got.Entries), got.Selection.Named)
	}
	limited := 0
	for _, exclusion := range got.Excluded {
		if exclusion.Reason == "entry_limit" {
			limited++
		}
	}
	if limited != 21-memory.RelatedEntries {
		t.Fatalf("entry limit exclusions: %+v", got.Excluded)
	}
	var large []memory.Entry
	for i := range 6 {
		entry := typedEntry("workspace", "explicit", "decision", fmt.Sprintf("decision-deploy-%d", i), "Deploy plan.", "", uint64(i+1))
		entry.Content = fmt.Sprintf("Deploy plan %d. %s", i, strings.Repeat("x", 790-16))
		entry.Metadata.Detail = strings.Repeat("d", memory.MaxTypedDetail)
		large = append(large, entry)
	}
	bounded, err := memory.RelatedRecall(large, "deploy", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(bounded.Entries) == 0 || len(bounded.Entries) == len(large) || bounded.Selection.Bytes > memory.RelatedBytes ||
		reason(bounded.Excluded, large[len(large)-1].ID) != "byte_limit" && reason(bounded.Excluded, large[0].ID) != "byte_limit" {
		t.Fatalf("byte budget: %d loaded, %d bytes, %+v", len(bounded.Entries), bounded.Selection.Bytes, bounded.Excluded)
	}
}
