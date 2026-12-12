package protocol

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestGoalDefinitionStrictlyPreservesNativeOriginal(t *testing.T) {
	doc := `{"version":1,"original":{"text":"Keep original","native":9007199254740993},"caller":{"kind":"human"},"native":9007199254740997}`
	data := fmt.Sprintf(`{"sequence":1,"revision":1,"time":"2026-11-08T00:00:00Z","sha256":"%x","change":{"id":"intent","workspace":"/work","request_id":"intake","expected_revision":0,"document":%s}}`, sha256.Sum256([]byte(doc)), doc)
	var record IntentRecord
	if err := json.Unmarshal([]byte(data), &record); err != nil {
		t.Fatal(err)
	}
	definition := `{"objective":"Keep the task","scope":[],"exclusions":[],"constraints":[],"criteria":[{"id":"c1","text":"Observe the original outcome"}]}`
	block := `{"version":1,"definition":` + definition + `}`
	got, err := ParseGoalDefinition(GoalIntentFence+"\n"+block+"\n```", record)
	if err != nil || !strings.Contains(string(got), "9007199254740993") || !strings.Contains(string(got), "9007199254740997") {
		t.Fatalf("native original lost: %s %v", got, err)
	}
	for _, bad := range []string{
		strings.Replace(block, `"version":1`, `"version":1,"version":1`, 1),
		strings.Replace(block, `"objective":`, `"approved":true,"objective":`, 1),
		strings.Replace(block, `"version":1`, `"version":2`, 1),
		strings.Replace(block, `"version":1`, `"original":{"text":"replacement"},"version":1`, 1),
	} {
		if _, err := ParseGoalDefinition(GoalIntentFence+"\n"+bad+"\n```", record); err == nil {
			t.Fatalf("accepted malformed definition: %s", bad)
		}
	}
	if _, err := ParseGoalDefinition(GoalIntentFence+"\n"+block+"\n```\n"+GoalIntentFence+"\n"+block+"\n```", record); err == nil {
		t.Fatal("accepted duplicate definition blocks")
	}
}

func TestGoalChecksRequireEveryVerificationStep(t *testing.T) {
	plan := Plan{Version: 1, Steps: []PlanStep{{ID: "test", Title: "Run tests", Verification: true}, {ID: "typecheck", Title: "Check types", Verification: true}}}
	text := GoalChecksFence + "\n" + `{"version":1,"checks":[{"step_id":"test","argv":["go","test","./..."],"cwd":"/work"}]}` + "\n```"
	if _, err := ParseGoalChecks(text, plan, "/work"); err == nil {
		t.Fatal("missing verification step accepted")
	}
	plan.Steps = plan.Steps[:1]
	if _, err := ParseGoalChecks(text, plan, "/work"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(text, `"/work"`, `"/elsewhere"`, 1),
		strings.Replace(text, `"/work"`, `"/work/subdirectory"`, 1),
		strings.Replace(text, `"test"`, `"unplanned"`, 1),
		strings.Replace(text, `"go"`, `""`, 1),
		strings.Replace(text, `"version":1`, `"version":1,"approve":true`, 1),
	} {
		if _, err := ParseGoalChecks(bad, plan, "/work"); err == nil {
			t.Fatalf("accepted invalid required check: %s", bad)
		}
	}
}

func TestRelayDetectionKeepsTheRecordedInstructionForms(t *testing.T) {
	const recorded = " When you end with a plan for a change, put two more blocks before the plan block. First, exactly one ```biv-intent" +
		` block: {"version":1,"definition":{"objective":"...","scope":[],"exclusions":[],"constraints":[],"criteria":[{"id":"c1","text":"Observable outcome"}]}} ` +
		"stating the original outcome as observable criteria, without widening it. Then exactly one ```biv-checks" +
		` block: {"version":1,"checks":[{"step_id":"verification-step-id","argv":["program","arg"],"cwd":"/absolute/workspace"}]}. ` +
		"Include at least one verification step and cover every verification step with concrete commands. The cwd must be the exact workspace; select subdirectories with command arguments. " +
		"Once the user starts the plan these checks are pinned and a repair cannot remove them. An answer without a plan has neither block."
	for _, instructions := range []string{
		recorded,
		RelayPlanInstructions(),
	} {
		if !AskedForRelayTerms("earlier instructions\n" + instructions + "\nlater instructions") {
			t.Fatal("a recorded relay request no longer names its terms")
		}
	}
	if AskedForRelayTerms("A plan may have checks, but this request never selected the relay contract.") {
		t.Fatal("ordinary prose was mistaken for the relay contract")
	}
}
