package memory_test

import (
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/memory"
)

func presumptionMeta(kind, state string, presumption *memory.Presumption) *memory.Metadata {
	return &memory.Metadata{V: memory.TypedVersion, Type: kind, UID: "m-aaaaaaaaaaaaaaaaaaaa", Kind: "inferred", State: state,
		Reason: "Seen in two sessions", Presumption: presumption, Sources: []memory.Source{{Workspace: "/work", RunID: "R1",
			Sequence: 3, SHA256: strings.Repeat("a", 64), Quote: "표가 낫다", Start: 0, End: 5, Speaker: "owner"}}}
}

func TestPresumptionMetadataShape(t *testing.T) {
	confirmed := &memory.Presumption{Sessions: []string{"S1", "goal:G2"}, ConfirmedIn: "goal:G2"}
	for _, valid := range []*memory.Metadata{
		presumptionMeta("preference", "held", &memory.Presumption{Sessions: []string{"S1"}}),
		presumptionMeta("lesson", "active", confirmed),
	} {
		if err := valid.Validate(); err != nil {
			t.Fatalf("%+v: %v", valid.Presumption, err)
		}
	}
	if !presumptionMeta("preference", "active", confirmed).Presumed() ||
		presumptionMeta("preference", "held", &memory.Presumption{Sessions: []string{"S1"}}).Presumed() {
		t.Fatal("Presumed does not follow confirmation")
	}
	explicit := presumptionMeta("preference", "active", confirmed)
	explicit.Kind = "explicit"
	untyped := presumptionMeta("preference", "active", confirmed)
	untyped.V, untyped.Type, untyped.UID = 0, "", ""
	for name, invalid := range map[string]*memory.Metadata{
		"held but confirmed":  presumptionMeta("preference", "held", confirmed),
		"one session":         presumptionMeta("preference", "active", &memory.Presumption{Sessions: []string{"S1"}, ConfirmedIn: "S1"}),
		"confirmed elsewhere": presumptionMeta("preference", "active", &memory.Presumption{Sessions: []string{"S1", "S2"}, ConfirmedIn: "S3"}),
		"repeated session":    presumptionMeta("preference", "held", &memory.Presumption{Sessions: []string{"S1", "S1"}}),
		"bad session":         presumptionMeta("preference", "held", &memory.Presumption{Sessions: []string{"a b"}}),
		"decision":            presumptionMeta("decision", "held", &memory.Presumption{Sessions: []string{"S1"}}),
		"explicit":            explicit,
		"untyped":             untyped,
	} {
		if err := invalid.Validate(); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}

func TestPresumptionRendersMarkedWithEvidence(t *testing.T) {
	entry := memory.Entry{Key: memory.Key{Scope: "user", ID: "preference-tables"}, Revision: 7,
		Content: "The owner prefers tables.", Metadata: presumptionMeta("preference", "active",
			&memory.Presumption{Sessions: []string{"S1", "S2"}, ConfirmedIn: "S2"})}
	_, text, err := memory.RenderBundle([]memory.Entry{entry})
	if err != nil {
		t.Fatal(err)
	}
	if want := memory.BundleHeader + memory.BundlePresumedNote + `{"type":"preference","scope":"user","name":"preference-tables",` +
		`"text":"The owner prefers tables.","basis":"presumed","evidence":["표가 낫다"]}` + "\n"; text != want {
		t.Fatalf("rendered:\n%s\nwant:\n%s", text, want)
	}
	plain := bundleEntry("preference", "user", "preference-quiet", 3, 0)
	_, text, err = memory.RenderBundle([]memory.Entry{plain})
	if err != nil || strings.Contains(text, memory.BundlePresumedNote) || strings.Contains(text, "evidence") {
		t.Fatalf("a bundle without presumptions changed: %q %v", text, err)
	}
	lesson := entry
	lesson.Key.ID, lesson.Content = "lesson-tables", "Tables land better than prose."
	lesson.Metadata = presumptionMeta("lesson", "active", entry.Metadata.Presumption)
	related, err := memory.RelatedRecall([]memory.Entry{lesson}, "tables", nil)
	if err != nil || len(related.Entries) != 1 {
		t.Fatalf("a confirmed presumption was not recalled: %+v %v", related, err)
	}
}
