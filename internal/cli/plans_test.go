package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func planHarness(t *testing.T, receipt, events string) harness {
	t.Helper()
	return newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("plan query performed a mutation: %s %s", r.Method, r.URL)
		}
		switch r.URL.Path {
		case "/v1/runs/recce_1":
			sendJSON(t, w, receipt)
		case "/v1/runs/recce_1/events":
			if r.URL.RawQuery != "after=0" {
				t.Errorf("plan query skipped source history: %s", r.URL.RawQuery)
			}
			sendJSON(t, w, events)
		default:
			t.Errorf("unexpected plan operation: %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func TestPlanReadsCanonicalPlanProposalWithCompleteSource(t *testing.T) {
	const body = `{"version":1,"steps":[{"id":"edit","title":"Change the parser","verification":false},{"id":"check","title":"Run focused tests","verification":true}]}`
	content := "Inspection findings.\n```biv-plan\n" + body + "\n```\n"
	encoded, err := json.Marshal(content)
	if err != nil {
		t.Fatal(err)
	}
	const receipt = `{"id":"recce_1","state":"completed","sequence":4,"request":{"mode":"plan"},"future":{"n":9007199254740993}}`
	source := fmt.Sprintf(`{"sequence":3,"run_id":"recce_1","kind":"message","message":{"role":"assistant","content":%s,"native":{"signature":"opaque"}},"future":9007199254740993}`, encoded)
	events := "{\"sequence\":1,\"run_id\":\"recce_1\",\"kind\":\"text_delta\",\"text\":\"draft\"}\n" +
		"{\"sequence\":2,\"run_id\":\"recce_1\",\"kind\":\"future_kind\",\"unknown\":true}\n" +
		source + "\n" + `{"sequence":4,"run_id":"recce_1","kind":"state","run":` + receipt + "}\n"
	h := planHarness(t, receipt, events)
	output, err := h.run(bounded(t), "plan", "show", "recce_1")
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]json.RawMessage
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatal(err)
	}
	if len(result) != 3 {
		t.Fatalf("unexpected derived receipt fields: %s", output)
	}
	equalJSON(t, result["run"], receipt)
	equalJSON(t, result["source"], source)
	equalJSON(t, result["plan"], body)
}

func TestPlanRejectsInvalidOrAmbiguousModelBlocks(t *testing.T) {
	const step = `{"id":"one","title":"Inspect","verification":false}`
	const valid = `{"version":1,"steps":[` + step + `]}`
	wrap := func(body string) string { return "```biv-plan\n" + body + "\n```" }
	cases := map[string]string{
		"missing":          "No structured proposal.",
		"unfinished":       "```biv-plan\n" + valid,
		"two blocks":       wrap(valid) + "\n" + wrap(valid),
		"wrong version":    wrap(`{"version":2,"steps":[` + step + `]}`),
		"empty":            wrap(`{"version":1,"steps":[]}`),
		"duplicate IDs":    wrap(`{"version":1,"steps":[` + step + `,` + step + `]}`),
		"invalid ID":       wrap(`{"version":1,"steps":[{"id":"../x","title":"Inspect"}]}`),
		"empty title":      wrap(`{"version":1,"steps":[{"id":"one","title":" "}]}`),
		"multiline title":  wrap(`{"version":1,"steps":[{"id":"one","title":"one\ntwo"}]}`),
		"terminal control": wrap(`{"version":1,"steps":[{"id":"one","title":"\u001b[2J"}]}`),
		"long title":       wrap(`{"version":1,"steps":[{"id":"one","title":"` + strings.Repeat("x", 257) + `"}]}`),
		"claimed approval": wrap(`{"version":1,"steps":[` + step + `],"approved":true}`),
		"claimed progress": wrap(`{"version":1,"steps":[{"id":"one","title":"Inspect","status":"completed"}]}`),
		"trailing JSON":    wrap(valid + `{}`),
		"oversized":        wrap(valid + strings.Repeat(" ", 64<<10)),
	}
	steps := make([]string, 65)
	for i := range steps {
		steps[i] = fmt.Sprintf(`{"id":"s%d","title":"Inspect"}`, i)
	}
	cases["too many steps"] = wrap(`{"version":1,"steps":[` + strings.Join(steps, ",") + `]}`)
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			encoded, err := json.Marshal(content)
			if err != nil {
				t.Fatal(err)
			}
			const receipt = `{"id":"recce_1","state":"completed","sequence":2,"request":{"mode":"plan"}}`
			events := fmt.Sprintf("{\"sequence\":1,\"run_id\":\"recce_1\",\"kind\":\"message\",\"message\":{\"role\":\"assistant\",\"content\":%s}}\n", encoded) +
				`{"sequence":2,"run_id":"recce_1","kind":"state","run":` + receipt + "}\n"
			h := planHarness(t, receipt, events)
			output, err := h.run(bounded(t), "plan", "show", "recce_1")
			if !errors.Is(err, protocol.ErrPlan) || len(output) != 0 {
				t.Fatalf("invalid model proposal appeared usable: %v %s", err, output)
			}
			if errors.Is(err, protocol.ErrNoPlan) != (name == "missing") {
				t.Fatalf("a reply without a plan block and an invalid block were not told apart: %v", err)
			}
		})
	}
}

func TestPlanRequiresSuccessfulPlanWithoutFetchingActiveHistory(t *testing.T) {
	for _, tc := range []struct{ state, mode string }{
		{"running", "plan"}, {"failed", "plan"}, {"cancelled", "plan"}, {"interrupted", "plan"}, {"completed", "work"},
	} {
		t.Run(tc.state+"/"+tc.mode, func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/runs/recce_1" {
					t.Errorf("unavailable plan fetched history or mutated runtime: %s %s", r.Method, r.URL)
				}
				sendJSON(t, w, fmt.Sprintf(`{"id":"recce_1","state":%q,"sequence":2,"request":{"mode":%q}}`, tc.state, tc.mode))
			})
			output, err := h.run(bounded(t), "plan", "show", "recce_1")
			if !errors.Is(err, protocol.ErrPlan) || len(output) != 0 {
				t.Fatalf("unavailable proposal was published: %v %s", err, output)
			}
		})
	}
}

func TestPlanDoesNotUseAnEarlierDraftOrIncompleteHistory(t *testing.T) {
	content, err := json.Marshal("```biv-plan\n" + `{"version":1,"steps":[{"id":"one","title":"Inspect"}]}` + "\n```")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, last string
		final      uint64
		want       error
		answered   bool
	}{
		{"later unstructured answer", `{"sequence":2,"run_id":"recce_1","kind":"message","message":{"role":"assistant","content":"Revised answer without a plan."}}`, 2, protocol.ErrPlan, true},
		{"unfinished tool group", `{"sequence":2,"run_id":"recce_1","kind":"message","message":{"role":"assistant","tool_calls":[{"id":"call"}]}}`, 2, protocol.ErrPlan, false},
		{"missing final sequence", "", 3, protocol.ErrProtocol, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			receipt := fmt.Sprintf(`{"id":"recce_1","state":"completed","sequence":%d,"request":{"mode":"plan"}}`, tc.final)
			events := fmt.Sprintf("{\"sequence\":1,\"run_id\":\"recce_1\",\"kind\":\"message\",\"message\":{\"role\":\"assistant\",\"content\":%s}}\n", content)
			if tc.last != "" {
				events += tc.last + "\n"
			}
			h := planHarness(t, receipt, events)
			output, err := h.run(bounded(t), "plan", "show", "recce_1")
			if !errors.Is(err, tc.want) || len(output) != 0 {
				t.Fatalf("stale or incomplete proposal was published: %v %s", err, output)
			}
			if errors.Is(err, protocol.ErrNoPlan) != tc.answered {
				t.Fatalf("only a final reply without a plan block is a plan-less answer: %v", err)
			}
		})
	}
}
