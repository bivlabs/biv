package protocol

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
)

func inboxEntryJSON(key, title string, count int, state string) string {
	return `{"key":"p` + strings.Repeat(key, 24) + `","title":"` + title + `","content":"Detail","rationale":"Outside the task.",` +
		`"count":` + strconv.Itoa(count) + `,"first_seen":"2026-11-10T00:00:00Z","last_seen":"2026-11-11T00:00:00Z",` +
		`"sources":[{"run_id":"run","sequence":4,"sha256":"` + strings.Repeat("c", 64) + `","item_id":"idea"}],"state":"` + state + `"}`
}

func TestProposalInboxRoundTripKeepsEngineJSON(t *testing.T) {
	raw := `{"workspace":"/work","entries":[` + inboxEntryJSON("a", "CSV export", 1, "recorded") + `,` +
		inboxEntryJSON("b", "Dark theme", 3, "in_report") + `,` + inboxEntryJSON("c", "Offline mode", 2, "recorded") +
		`],"native":9007199254740993}`
	var inbox ProposalInbox
	if err := json.Unmarshal([]byte(raw), &inbox); err != nil {
		t.Fatal(err)
	}
	if out, err := json.Marshal(inbox); err != nil || string(out) != raw {
		t.Fatalf("inbox JSON changed: %s %v", out, err)
	}
	recorded := inbox.Recorded()
	if len(recorded) != 2 || recorded[0].Title != "CSV export" || recorded[1].Count != 2 {
		t.Fatalf("recorded entries lost their inbox order: %+v", recorded)
	}
	for _, invalid := range []string{
		strings.Replace(raw, `"key":"paaaaaaaaaaaaaaaaaaaaaaaa"`, `"key":"other"`, 1),
		strings.Replace(raw, `"state":"in_report"`, `"state":"approved"`, 1),
		strings.Replace(raw, `"workspace":"/work"`, `"workspace":"work"`, 1),
		strings.Replace(raw, `"count":3`, `"count":0`, 1),
		strings.Replace(raw, inboxEntryJSON("c", "Offline mode", 2, "recorded"), inboxEntryJSON("a", "Offline mode", 2, "recorded"), 1),
	} {
		if err := json.Unmarshal([]byte(invalid), new(ProposalInbox)); !errors.Is(err, ErrProtocol) {
			t.Fatalf("invalid inbox accepted: %v\n%s", err, invalid)
		}
	}
}

func TestInboxLineNamesCountAndTopThreeByCount(t *testing.T) {
	entries := []ProposalInboxEntry{{Title: "CSV export", Count: 1}, {Title: "Dark theme", Count: 3},
		{Title: "Offline mode", Count: 2}, {Title: "Sync", Count: 1}}
	if line := InboxLine(entries); line != "ideas inbox: 4 new · Dark theme ×3 · Offline mode ×2 · CSV export" {
		t.Fatalf("unexpected report line: %q", line)
	}
	if line := InboxLine(nil); line != "" {
		t.Fatalf("an empty inbox produced a line: %q", line)
	}
}

func TestProposalStateChangeRequestIDIsDerivedFromTheExactChange(t *testing.T) {
	key := "p" + strings.Repeat("a", 24)
	change := NewProposalStateChange("/work", key, ProposalRecorded, ProposalChosen)
	if change.Validate() != nil || change != NewProposalStateChange("/work", key, ProposalRecorded, ProposalChosen) {
		t.Fatalf("change is invalid or not repeatable: %+v", change)
	}
	if NewProposalStateChange("/work", key, ProposalInReport, ProposalChosen).RequestID == change.RequestID {
		t.Fatal("a different compare-and-set state reused the request ID")
	}
	for _, invalid := range []ProposalStateChange{
		NewProposalStateChange("work", key, ProposalRecorded, ProposalChosen),
		NewProposalStateChange("/work", "pzz", ProposalRecorded, ProposalChosen),
		NewProposalStateChange("/work", key, ProposalChosen, ProposalRecorded),
		NewProposalStateChange("/work", key, "approved", ProposalChosen),
	} {
		if !errors.Is(invalid.Validate(), ErrInvalid) {
			t.Fatalf("invalid change accepted: %+v", invalid)
		}
	}
}

func TestPlanningInstructionsKeepProposalsOutOfThePlan(t *testing.T) {
	for name, instructions := range map[string]string{
		"plan": ApplicationInstructions("plan"), "relay": ApplicationInstructions("plan") + RelayPlanInstructions(),
		"agent": AgentPlanInstructions(), "goal": GoalPlanningInstructions(),
	} {
		if !strings.Contains(instructions, ProposalPlanBoundary) {
			t.Fatalf("%s planning does not keep proposals out of plan steps, checks and done criteria", name)
		}
	}
	if strings.Contains(ApplicationInstructions("work"), ProposalPlanBoundary) {
		t.Fatal("Work, which makes no plan, received the planning boundary")
	}
}
