package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/bivlabs/biv/core/internal/memory"
)

func TestRecoveryLearningSourcesUsePublicBytesAndKeepOlderSourceHashes(t *testing.T) {
	j := goalJournalFixture(t)
	event := recoveryStoreEvent(t, j)
	event.Recovery.Binding.Epoch = "private-proof-marker"
	if _, err := j.append(event); err != nil {
		t.Fatal(err)
	}
	engine := &Engine{goals: map[string]*goalJournal{j.goal.ID: j}, runs: map[RunID]*activeRun{}}
	source := memory.Source{Workspace: j.goal.Spec.Template.Workspace, RunID: j.goal.ID, Sequence: j.goal.Sequence}

	facts, err := goalSourceFacts(j, source)
	if err != nil {
		t.Fatal(err)
	}
	projected, err := json.Marshal(facts.record.GoalEvent)
	if err != nil || bytes.Contains(projected, []byte("private-proof-marker")) ||
		facts.record.GoalEvent.RecoveryReviewRef == nil || facts.text != string(projected) ||
		facts.sha256 != fmt.Sprintf("%x", sha256.Sum256(projected)) {
		t.Fatalf("learning source text/hash did not use the safe event: %s %v", projected, err)
	}
	raw, err := aarReferenceDataLocked(j, engine.runs, j.goal, []MemorySourceRecord{facts.record}, nil)
	if err != nil || bytes.Contains(raw, []byte("private-proof-marker")) {
		t.Fatalf("AAR exposed proof: %s %v", raw, err)
	}
	var aar aarReferenceData
	if err := json.Unmarshal(raw, &aar); err != nil {
		t.Fatal(err)
	}
	progress := aar.AAR["progress"].Items
	if len(progress) != 1 || progress[0].Ref.Sequence != source.Sequence || progress[0].Ref.SHA256 != facts.sha256 {
		t.Fatalf("AAR reference hash differs from its public source: %+v", progress)
	}
	for _, older := range j.events[:len(j.events)-1] {
		oldBytes, err := json.Marshal(older)
		if err != nil {
			t.Fatal(err)
		}
		oldSource := source
		oldSource.Sequence = older.Sequence
		oldFacts, err := goalSourceFacts(j, oldSource)
		if err != nil || oldFacts.sha256 != fmt.Sprintf("%x", sha256.Sum256(oldBytes)) || oldFacts.text != string(oldBytes) {
			t.Fatalf("older source bytes/hash changed at %d: %v", older.Sequence, err)
		}
	}
}
