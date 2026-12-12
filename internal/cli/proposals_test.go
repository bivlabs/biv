package cli_test

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

const separateProposal = "```biv-proposals\n" +
	`{"version":1,"items":[{"id":"later","title":"Optional UI","detail":"Consider a UI in a later task.","rationale":"This task only requests a parser."}]}` +
	"\n```"

func TestProposalBlocksNeverBecomePlanStepsOrApproval(t *testing.T) {
	text := separateProposal + "\n```biv-plan\n" +
		`{"version":1,"steps":[{"id":"parser","title":"Implement the parser","verification":false}]}` + "\n```"
	items, found, err := protocol.ParseProposals(text)
	if err != nil || !found || len(items) != 1 || items[0].ID != "later" {
		t.Fatalf("separate proposal missing: %+v %t %v", items, found, err)
	}
	plan, err := protocol.ParsePlan(text)
	if err != nil || len(plan.Steps) != 1 || plan.Steps[0].ID != "parser" {
		t.Fatalf("proposal contaminated the plan: %+v %v", plan, err)
	}
	for _, invalid := range []string{
		separateProposal + "\n" + separateProposal,
		strings.TrimSuffix(separateProposal, "\n```"),
		strings.Replace(separateProposal, `"version":1`, `"version":2`, 1),
		strings.Replace(separateProposal, `"id":"later"`, `"id":"later","approved":true`, 1),
	} {
		if _, present, err := protocol.ParseProposals(invalid); !present || err == nil {
			t.Fatalf("malformed/authority-claiming block became a valid report: %t %v", present, err)
		}
	}
}

func TestProposalCollectionUsesOnlyTheLatestSourceAndMakesNoWorkRequest(t *testing.T) {
	hash := strings.Repeat("a", 64)
	intent := protocol.IntentReference{ID: "intent", Revision: 2, SHA256: hash}
	for _, tc := range []struct {
		name, last string
		found, bad bool
		unpinned   bool
	}{
		{"separate", separateProposal, true, false, false},
		{"separate without an admitted intent", separateProposal, true, false, true},
		{"no current proposals", "Nothing else to propose.", false, false, false},
		{"invalid current proposal", strings.Replace(separateProposal, `"version":1`, `"version":9`, 1), false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			earlier := fmt.Sprintf(`{"sequence":1,"run_id":"run","kind":"message","message":{"role":"assistant","content":%q}}`, separateProposal)
			source := fmt.Sprintf(`{"sequence":2,"run_id":"run","kind":"message","message":{"role":"assistant","content":%q},"native":9007199254740993}`, tc.last)
			sum := fmt.Sprintf("%x", sha256.Sum256([]byte(source)))
			reports := 0
			var firstBody string
			admitted, want := `,"request":{"intent":{"id":"intent","revision":2,"sha256":"`+hash+`"}}`, intent
			if tc.unpinned {
				admitted, want = `,"request":{}`, protocol.IntentReference{}
			}
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/runs/run":
					sendJSON(t, w, `{"id":"run","state":"completed","sequence":3`+admitted+`}`)
				case "GET /v1/runs/run/events":
					sendJSON(t, w, earlier+"\n"+source+"\n"+`{"sequence":3,"run_id":"run","kind":"state"}`+"\n")
				case "POST /v1/runs/run/proposals":
					reports++
					var input protocol.ProposalReport
					raw, err := io.ReadAll(r.Body)
					if err == nil {
						err = json.Unmarshal(raw, &input)
					}
					if err != nil {
						t.Error(err)
						w.WriteHeader(400)
						return
					}
					if tc.unpinned == strings.Contains(string(raw), `"intent":`) || input.NoIntent != tc.unpinned {
						t.Errorf("collection did not post the run's intent, or posted one it does not have: %s", raw)
					}
					if input.SourceSequence != 2 || input.SourceSHA256 != sum || input.Intent != want ||
						len(input.Items) != 1 || input.Items[0].ID != "later" {
						t.Errorf("collection changed the observed source: %+v", input)
					}
					body, err := json.Marshal(input)
					if err != nil {
						t.Error(err)
						return
					}
					if firstBody == "" {
						firstBody = string(body)
					} else {
						equalJSON(t, body, firstBody)
					}
					sendJSON(t, w, `{"sequence":4,"run_id":"run","kind":"proposal_recorded","proposal":`+string(body)+`,"future":9007199254740997}`)
				default:
					t.Errorf("proposal collection attempted another operation: %s %s", r.Method, r.URL)
					w.WriteHeader(500)
				}
			})
			for range 2 {
				output, err := h.run(bounded(t), "proposals", "collect", "run")
				if (err != nil) != tc.bad {
					t.Fatalf("unexpected collection outcome: %v", err)
				}
				if tc.bad {
					if len(output) != 0 {
						t.Fatal("invalid source emitted a successful report")
					}
					continue
				}
				var result protocol.ProposalCollection
				if err := json.Unmarshal(output, &result); err != nil {
					t.Fatal(err)
				}
				if result.Found != tc.found || result.Source == nil || result.Source.Sequence != 2 {
					t.Fatalf("collection used stale text: %+v", result)
				}
				if tc.found && (!strings.Contains(string(output), "9007199254740993") ||
					!strings.Contains(string(output), "9007199254740997") || result.Report == nil) {
					t.Fatal("complete original source or receipt was lost")
				}
			}
			if tc.found && reports != 2 || !tc.found && reports != 0 {
				t.Fatalf("unexpected metadata write count: %d", reports)
			}
		})
	}
}

func TestProposalReceiptsRejectSubstitutedReports(t *testing.T) {
	hash := strings.Repeat("b", 64)
	input := protocol.ProposalReport{RequestID: "report", SourceSequence: 2, SourceSHA256: hash,
		Intent: protocol.IntentReference{ID: "intent", Revision: 1, SHA256: hash},
		Items:  []protocol.Proposal{{ID: "later", Title: "Later work", Detail: "Keep this separate.", Rationale: "Outside the task."}}}
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	valid := `{"sequence":4,"run_id":"run","kind":"proposal_recorded","proposal":` + string(body) + `}`
	for _, altered := range []string{
		strings.Replace(valid, `"run_id":"run"`, `"run_id":"other"`, 1),
		strings.Replace(valid, `"request_id":"report"`, `"request_id":"other"`, 1),
		strings.Replace(valid, `"revision":1`, `"revision":2`, 1),
		strings.Replace(valid, `"source_sequence":2`, `"source_sequence":1`, 1),
		strings.Replace(valid, "Keep this separate.", "Do different work.", 1),
	} {
		t.Run(altered, func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) { sendJSON(t, w, altered) })
			if _, err := client.New(h.socket).RecordProposals(bounded(t), "run", input); !errors.Is(err, protocol.ErrProtocol) {
				t.Fatalf("substituted report receipt accepted: %v", err)
			}
		})
	}
}
