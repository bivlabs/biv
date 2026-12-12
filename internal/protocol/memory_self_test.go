package protocol

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func selfEntryJSON(meta string) string {
	return `{"scope":"user","id":"lesson-twin-docs","revision":3,"content":"Update the Korean twin of every changed document.",` +
		`"retracted":false,"origin":{"kind":"memory_policy","run_id":"X1"},"updated_at":"2026-11-21T10:00:00Z","metadata":{` + meta +
		`,"kind":"inferred","state":"active","reason":"The user corrected a missing twin","sources":[{"workspace":"/work",` +
		`"run_id":"R1","sequence":1,"sha256":"` + strings.Repeat("9c", 32) + `","quote":"be my sapper","start":0,"end":12,"speaker":"owner"}]}}`
}

func TestSelfLessonMetadata(t *testing.T) {
	var e MemoryEntry
	if err := json.Unmarshal([]byte(selfEntryJSON(`"v":1,"type":"lesson","subject":"self","side":"improve",`+
		`"self":{"units":["S1","goal:G2"],"confirmed_in":"goal:G2"}`)), &e); err != nil {
		t.Fatal(err)
	}
	if !e.Metadata.SelfLesson() || e.Metadata.Side != SelfImprove || e.Metadata.Self == nil ||
		len(e.Metadata.Self.Units) != 2 || e.Metadata.Self.ConfirmedIn != "goal:G2" {
		t.Fatalf("the self lesson was not read: %+v", e.Metadata)
	}
	var lesson MemoryEntry
	if err := json.Unmarshal([]byte(selfEntryJSON(`"v":1,"type":"lesson"`)), &lesson); err != nil || lesson.Metadata.SelfLesson() {
		t.Fatalf("a lesson without a subject reads as a self lesson: %v", err)
	}
	for name, meta := range map[string]string{
		"a subject without a side":  `"v":1,"type":"lesson","subject":"self"`,
		"a side without a subject":  `"v":1,"type":"lesson","side":"improve"`,
		"an unknown side":           `"v":1,"type":"lesson","subject":"self","side":"maybe"`,
		"a self preference":         `"v":1,"type":"preference","subject":"self","side":"sustain"`,
		"a count without a subject": `"v":1,"type":"lesson","self":{"units":["S1"]}`,
		"an untyped self mark":      `"subject":"self","side":"sustain"`,
	} {
		if err := json.Unmarshal([]byte(selfEntryJSON(meta)), &e); !errors.Is(err, ErrProtocol) {
			t.Errorf("%s was accepted: %v", name, err)
		}
	}
}

func TestSelfInstructionsInTheExtraction(t *testing.T) {
	if !strings.HasSuffix(MemoryExtractionInstructions(), memorySelfInstructions) {
		t.Error("an extraction is not told how self lessons are made")
	}
	for _, want := range []string{`"subject":"self"`, `"side":"improve"`, `"sustain"`} {
		if !strings.Contains(memorySelfInstructions, want) {
			t.Errorf("the self-lesson instructions lack %s", want)
		}
	}
}
