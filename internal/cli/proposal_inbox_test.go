package cli_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/protocol"
)

var (
	csvKey   = "p" + strings.Repeat("a", 24)
	themeKey = "p" + strings.Repeat("b", 24)
)

func inboxJSON(workspace string) string {
	entry := func(key, title string, count int, state string) map[string]any {
		return map[string]any{"key": key, "title": title, "content": "Detail", "rationale": "Outside the task.", "count": count,
			"first_seen": "2026-11-10T00:00:00Z", "last_seen": "2026-11-11T00:00:00Z", "state": state,
			"sources": []any{map[string]any{"run_id": "run", "sequence": 4, "sha256": strings.Repeat("c", 64), "item_id": "idea"}}}
	}
	data, _ := json.Marshal(map[string]any{"workspace": workspace, "native": json.RawMessage("9007199254740993"), "entries": []any{
		entry(csvKey, "CSV export", 2, "recorded"), entry(themeKey, "Dark theme", 1, "in_report")}})
	return string(data)
}

func inboxHarness(t *testing.T, conflict bool, changes *[]protocol.ProposalStateChange) harness {
	t.Helper()
	directory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := filepath.Abs(directory)
	if err != nil {
		t.Fatal(err)
	}
	return newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/proposals":
			if r.URL.Query().Get("workspace") != workspace {
				t.Errorf("inbox read another workspace: %s", r.URL)
			}
			sendJSON(t, w, inboxJSON(workspace))
		case "POST /v1/proposals/state":
			var change protocol.ProposalStateChange
			if err := json.NewDecoder(r.Body).Decode(&change); err != nil {
				t.Error(err)
			}
			*changes = append(*changes, change)
			if conflict {
				w.WriteHeader(http.StatusConflict)
				sendJSON(t, w, `{"error":"proposal state changed"}`)
				return
			}
			w.WriteHeader(http.StatusCreated)
			data, _ := json.Marshal(map[string]any{"workspace": change.Workspace, "key": change.Key, "from": change.From, "to": change.To,
				"request_id": change.RequestID, "revision": 7, "changed_at": "2026-11-18T00:00:00Z"})
			sendJSON(t, w, string(data))
		default:
			t.Errorf("inbox command attempted another operation: %s %s", r.Method, r.URL)
			w.WriteHeader(500)
		}
	})
}

func TestProposalInboxListsTheWorkspaceEntries(t *testing.T) {
	var changes []protocol.ProposalStateChange
	h := inboxHarness(t, false, &changes)
	output, err := h.run(bounded(t), "proposals", "inbox")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	if len(lines) != 2 || strings.Join(strings.Fields(lines[0]), " ") != "recorded 2 CSV export "+csvKey ||
		strings.Join(strings.Fields(lines[1]), " ") != "in_report 1 Dark theme "+themeKey {
		t.Fatalf("unexpected inbox text:\n%s", output)
	}
	output, err = h.run(bounded(t), "proposals", "inbox", "--output", "json")
	if err != nil || !strings.Contains(string(output), "9007199254740993") {
		t.Fatalf("json inbox lost the engine's fields: %s %v", output, err)
	}
	if _, err := h.run(bounded(t), "proposals", "inbox", "--output", "yaml"); cli.ExitCode(err) != cli.ExitUsage {
		t.Fatalf("unknown output format accepted: %v", err)
	}
	if len(changes) != 0 {
		t.Fatal("reading the inbox changed a state")
	}
}

func TestProposalDecisionsCompareAndSetTheReadState(t *testing.T) {
	for _, tc := range []struct {
		verb, key, from, to string
	}{
		{"choose", csvKey, protocol.ProposalRecorded, protocol.ProposalChosen},
		{"leave", themeKey, protocol.ProposalInReport, protocol.ProposalLeft},
	} {
		t.Run(tc.verb, func(t *testing.T) {
			var changes []protocol.ProposalStateChange
			h := inboxHarness(t, false, &changes)
			output, err := h.run(bounded(t), "proposals", tc.verb, tc.key)
			if err != nil {
				t.Fatal(err)
			}
			want := protocol.NewProposalStateChange(changes[0].Workspace, tc.key, tc.from, tc.to)
			if len(changes) != 1 || changes[0] != want {
				t.Fatalf("decision did not post the read state as from: %+v", changes)
			}
			var receipt protocol.ProposalStateReceipt
			if err := json.Unmarshal(output, &receipt); err != nil || receipt.Revision != 7 || receipt.To != tc.to {
				t.Fatalf("receipt not printed: %s %v", output, err)
			}
		})
	}
}

func TestProposalDecisionRefusals(t *testing.T) {
	for _, tc := range []struct {
		name     string
		conflict bool
		args     []string
		code     int
	}{
		{"state changed meanwhile", true, []string{"choose", csvKey}, cli.ExitRefused},
		{"key not in the inbox", false, []string{"leave", "p" + strings.Repeat("f", 24)}, cli.ExitUsage},
		{"malformed key", false, []string{"choose", "idea"}, cli.ExitUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var changes []protocol.ProposalStateChange
			h := inboxHarness(t, tc.conflict, &changes)
			output, err := h.run(bounded(t), append([]string{"proposals"}, tc.args...)...)
			if code := cli.ExitCode(err); code != tc.code || len(output) != 0 {
				t.Fatalf("exit %d, want %d: %v %s", code, tc.code, err, output)
			}
			if tc.conflict && len(changes) != 1 || !tc.conflict && len(changes) != 0 {
				t.Fatalf("unexpected state changes: %+v", changes)
			}
		})
	}
}
