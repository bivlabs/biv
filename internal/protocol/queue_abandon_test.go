package protocol

import "testing"

func TestAnAbandonedQueuedTaskReads(t *testing.T) {
	change := QueueChange{QueueKey: QueueKey{Workspace: "/work", SessionID: "S1"}, RequestID: "r1", ExpectedRevision: 3, Action: "abandon", ItemID: "Q1"}
	if err := change.Validate(); err != nil {
		t.Fatal(err)
	}
	change.BeforeID = "Q2"
	if change.Validate() == nil {
		t.Fatal("an abandon with a place was accepted")
	}
	if !validQueueProgress(QueueProgress{ItemID: "Q1", State: "abandoned", RunID: "R1", Sequence: 9}) ||
		validQueueProgress(QueueProgress{ItemID: "Q1", State: "abandoned"}) {
		t.Fatal("the abandoned state")
	}
}
