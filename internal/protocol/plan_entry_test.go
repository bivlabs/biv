package protocol

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"
)

func TestPlanEntryUsesDeclaredCallerAndOriginalFolderState(t *testing.T) {
	for _, tc := range []struct {
		caller, folder, parent, want string
		index                        int
	}{
		{"human", "empty", "", "purpose", 1},
		{"human", "existing", "", "continuation-reason", 1},
		{"agent", "existing", "", "agent-brief", 1},
		{"human", "existing", "parent", "agent-brief", 1},
		{"human", "empty", "", "session-continuation", 2},
		{"", "empty", "", "caller-unrecorded", 1},
	} {
		t.Run(tc.want+tc.caller, func(t *testing.T) {
			event := entryFixture(t, tc.caller, tc.folder, tc.parent, tc.index)
			entry, err := DecodePlanEntry(event)
			if err != nil || entry.Interview != tc.want || entry.Observation.Kind != tc.folder ||
				entry.Delegated != (tc.parent != "") || entry.SessionIndex != tc.index {
				t.Fatalf("wrong entry path: %+v %v", entry, err)
			}
		})
	}
}

func TestPlanEntryRejectsSubstitutedAdmission(t *testing.T) {
	valid := entryFixture(t, "human", "empty", "", 1)
	for _, mutate := range []func(map[string]any){
		func(body map[string]any) { body["sequence"] = 2 },
		func(body map[string]any) { body["workspace_entry"].(map[string]any)["workspace"] = "/other" },
		func(body map[string]any) { body["run"].(map[string]any)["session_index"] = 0 },
		func(body map[string]any) { body["intent"] = nil },
		func(body map[string]any) {
			request := body["run"].(map[string]any)["request"].(map[string]any)
			request["intent"].(map[string]any)["revision"] = 2
		},
	} {
		var object map[string]any
		if err := json.Unmarshal(valid.raw, &object); err != nil {
			t.Fatal(err)
		}
		mutate(object)
		data, err := json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		var event Event
		if err := json.Unmarshal(data, &event); err != nil {
			t.Fatal(err)
		}
		if _, err := DecodePlanEntry(event); err == nil {
			t.Fatal("changed admission produced an entry path")
		}
	}
}

func entryFixture(t *testing.T, caller, folder, parent string, index int) Event {
	t.Helper()
	count := 0
	if folder == "existing" {
		count = 1
	}
	request := map[string]any{"workspace": "/work", "mode": "plan", "observe_workspace": true}
	body := map[string]any{
		"sequence": 1, "run_id": "run", "kind": "state",
		"run": map[string]any{"session_index": index, "parent_run_id": parent, "request": request},
		"workspace_entry": map[string]any{"workspace": "/work", "kind": folder, "entries": count,
			"files": count, "directories": 0, "other": 0, "complete": true, "limit": 1024,
			"captured_at": "2026-11-08T00:00:00Z"},
	}
	if caller != "" {
		doc := fmt.Sprintf(`{"version":1,"original":{"text":"original task"},"caller":{"kind":%q,"id":"caller"}}`, caller)
		sum := fmt.Sprintf("%x", sha256.Sum256([]byte(doc)))
		body["intent"] = map[string]any{"sequence": 1, "revision": 1, "time": "2026-11-08T00:00:00Z",
			"sha256": sum, "change": map[string]any{"id": "intent", "workspace": "/work", "request_id": "intake",
				"expected_revision": 0, "document": json.RawMessage(doc)}}
		request["intent"] = map[string]any{"id": "intent", "revision": 1, "sha256": sum}
	}
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	var event Event
	if err := json.Unmarshal(data, &event); err != nil {
		t.Fatal(err)
	}
	return event
}
