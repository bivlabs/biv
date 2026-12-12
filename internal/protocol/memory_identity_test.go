package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

func TestIdentityDraftAndInstructionsFitTheEngine(t *testing.T) {
	if IdentityDraft == "" || validIdentityText(IdentityDraft) != nil {
		t.Fatalf("the built-in identity does not fit: %d bytes", len(IdentityDraft))
	}
	if !strings.Contains(MemoryExtractionInstructions(), memoryIdentityInstructions) {
		t.Fatal("an extraction is not told how to change the identity record")
	}
	for _, want := range []string{`"identity"`, `"` + IdentityName + `"`, strconv.Itoa(IdentityLimit)} {
		if !strings.Contains(memoryIdentityInstructions, want) {
			t.Errorf("the identity instructions lack %s", want)
		}
	}
}

func TestIdentityFieldsOnTheWire(t *testing.T) {
	base := Request{}
	want := fmt.Sprint(base.Validate())
	for _, fits := range []string{IdentityDraft, strings.Repeat("x", IdentityLimit)} {
		base.IdentityDefault = fits
		if got := fmt.Sprint(base.Validate()); got != want {
			t.Errorf("an identity that fits changed validation: %s, want %s", got, want)
		}
	}
	for _, bad := range []string{strings.Repeat("x", IdentityLimit+1), "I am \xff"} {
		base.IdentityDefault = bad
		if err := base.Validate(); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "identity") {
			t.Errorf("identity_default %.24q was accepted: %v", bad, err)
		}
	}
	with, _ := json.Marshal(Request{IdentityDefault: "I am X."})
	without, _ := json.Marshal(Request{})
	baseline, _ := json.Marshal(MemoryDecisionRequest{RunID: "X1", IdentityBaseline: "I am X."})
	bare, _ := json.Marshal(MemoryDecisionRequest{RunID: "X1"})
	if !strings.Contains(string(with), `"identity_default":"I am X."`) || strings.Contains(string(without), "identity_default") ||
		string(baseline) != `{"run_id":"X1","identity_baseline":"I am X."}` || string(bare) != `{"run_id":"X1"}` {
		t.Fatalf("identity fields on the wire: %s %s %s %s", with, without, baseline, bare)
	}
}

func TestIdentityChangesReadAsIdentityRevised(t *testing.T) {
	var decision MemoryDecision
	if err := json.Unmarshal([]byte(`{"run_id":"X1","items":[{"index":0,"op":"revise",`+
		`"key":{"scope":"user","id":"identity-self"},"status":"adopted"}],"counts":{"presumed":0,"identity":1}}`), &decision); err != nil {
		t.Fatal(err)
	}
	counts := CountMemoryDecision(decision)
	if counts.Identity != 1 || counts.Line() != "memory corrected 1 · identity revised" {
		t.Fatalf("an identity revision reads %+v: %q", counts, counts.Line())
	}
	sum := counts.Add(MemoryChangeCounts{Added: 1, Identity: 1})
	if line := MemoryEndLine(sum.End(), MemoryEndCounts{Retracted: 1}); sum.Identity != 2 ||
		line != "memory +1 · corrected 1 · retracted 1 · identity revised" {
		t.Fatalf("summed identity changes read %+v: %q", sum, line)
	}
	if line := (MemoryChangeCounts{Added: 1}).Line(); strings.Contains(line, "identity") {
		t.Fatalf("a change without an identity change names one: %q", line)
	}
	for _, bad := range []string{`{"run_id":"X1","items":[],"counts":{"identity":1}}`,
		`{"run_id":"X1","items":[],"counts":{"identity":-1}}`} {
		if err := json.Unmarshal([]byte(bad), &decision); !errors.Is(err, ErrProtocol) {
			t.Errorf("decision %s was accepted: %v", bad, err)
		}
	}
}

func identityEntryJSON(scope, id, typ, state string, retracted bool) string {
	key := `"scope":"` + scope + `"`
	if scope == "workspace" {
		key += `,"workspace":"/work"`
	}
	return `{` + key + `,"id":"` + id + `","revision":5,"content":"Biv clears the way.","retracted":` +
		strconv.FormatBool(retracted) + `,"origin":{"kind":"memory_policy","run_id":"X1"},"updated_at":"2026-11-21T10:00:00Z",` +
		`"metadata":{"v":1,"type":"` + typ + `","kind":"explicit","state":"` + state + `","reason":"The user said who Biv is",` +
		`"detail":"I am Biv, a careful sapper.","sources":[{"workspace":"/work","run_id":"R1","sequence":1,` +
		`"sha256":"` + strings.Repeat("9c", 32) + `","quote":"be my sapper","start":0,"end":12,"speaker":"owner"}]}}`
}

func TestSnapshotIdentityIsTheActiveIdentityRecord(t *testing.T) {
	snapshot := func(entry string) MemorySnapshot {
		t.Helper()
		var s MemorySnapshot
		if err := json.Unmarshal([]byte(`{"revision":9,"entries":[`+entry+`]}`), &s); err != nil {
			t.Fatalf("snapshot %s: %v", entry, err)
		}
		return s
	}
	got := snapshot(identityEntryJSON("user", IdentityName, "identity", "active", false)).Identity()
	if got == nil || got.ID != IdentityName || got.Revision != 5 || got.Metadata.Detail != "I am Biv, a careful sapper." {
		t.Fatalf("the identity record was not found: %+v", got)
	}
	for name, entry := range map[string]string{
		"held":      identityEntryJSON("user", IdentityName, "identity", "held", false),
		"retracted": identityEntryJSON("user", IdentityName, "identity", "active", true),
		"lesson":    identityEntryJSON("user", IdentityName, "lesson", "active", false),
		"other id":  identityEntryJSON("user", "identity-other", "identity", "active", false),
		"workspace": identityEntryJSON("workspace", IdentityName, "identity", "active", false),
		"untyped": `{"scope":"user","id":"identity-self","revision":5,"content":"Biv clears the way.","retracted":false,` +
			`"origin":{"kind":"memory_policy","run_id":"X1"},"updated_at":"2026-11-21T10:00:00Z"}`,
	} {
		if snapshot(entry).Identity() != nil {
			t.Errorf("a %s record was taken as the identity", name)
		}
	}
}
