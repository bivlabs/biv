package protocol

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestLeadInstructionsGiveEachWorkTaskAScope(t *testing.T) {
	for _, light := range []bool{false, true} {
		scoped := LeadInstructions(leadSlotsFor(light))
		for _, want := range []string{"one Batch: a single task_graph call", "a write_scope, its Scope",
			"workspace-relative files or folders it alone may change", "refuses a write outside a TASK's Scope",
			"Scopes of TASKs in the same PHASE apart", "Scopes overlap with after", "no allow_exec run side by side",
			"builds, formatters and tests in a TASK of its own", "lock file or generated output, in exactly one Scope",
			"never combine write_scope with allow_delegate", "Scope for the area a TASK may change", RelayLeadFence} {
			if !strings.Contains(scoped, want) {
				t.Fatalf("with write scopes (light %v) the lead lacks %q: %q", light, want, scoped)
			}
		}
		if strings.Contains(scoped, "Work TASKs run one at a time") {
			t.Fatalf("with write scopes the lead still runs every Work TASK alone: %q", scoped)
		}
		start := strings.Index(scoped, "In your own messages")
		end := strings.Index(scoped, leadEnding)
		if start < 0 || end < start {
			t.Fatalf("no owner vocabulary in %q", scoped)
		}
		owner := strings.ToLower(scoped[start:end])
		for _, banned := range []string{"write_scope", "graph", "dag", "node"} {
			if strings.Contains(owner, banned) {
				t.Fatalf("the user's words include %q: %q", banned, owner)
			}
		}
		words := strings.ToLower(strings.NewReplacer("task_graph_status", "", "task_graph", "").Replace(scoped))
		for _, banned := range []string{"graph", "dag", "node"} {
			if strings.Contains(words, banned) {
				t.Fatalf("scoped lead instructions say %q outside the tool names: %q", banned, scoped)
			}
		}
	}
}

const scopedGraphView = `{"id":"G2","parent_run_id":"L1","root_run_id":"L1","request":{"request_id":"G2","nodes":[` +
	`{"task":{"request_id":"screen","prompt":"build the screen","role":"screen","model_slot":"work","batch":1,` +
	`"write_scope":["internal/tui"],"mode":"work","allow_write":true,"allow_exec":false,"allow_delegate":false,` +
	`"max_turns":20,"max_tokens":0,"timeout_seconds":900}},` +
	`{"task":{"request_id":"engine","prompt":"build the engine","role":"engine","model_slot":"work","batch":1,` +
	`"write_scope":["docs/a.md","internal/core"],"mode":"work","allow_write":true,"allow_exec":false,"allow_delegate":false,` +
	`"max_turns":20,"max_tokens":0,"timeout_seconds":900,"scope_note":"kept"}}]},` +
	`"nodes":[{"id":"screen","task_request_id":"graph:G2:screen","run_id":"R1","state":"running"},` +
	`{"id":"engine","task_request_id":"graph:G2:engine","run_id":"R2","state":"running"}],"state":"running"}`

func TestGraphWriteScopesRoundTrip(t *testing.T) {
	var view GraphView
	if err := json.Unmarshal([]byte(scopedGraphView), &view); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(view.Nodes[0].WriteScope, []string{"internal/tui"}) ||
		!slices.Equal(view.Nodes[1].WriteScope, []string{"docs/a.md", "internal/core"}) {
		t.Fatalf("Scopes not on the TASK views: %+v", view.Nodes)
	}
	if data, err := json.Marshal(view); err != nil || string(data) != scopedGraphView {
		t.Fatalf("graph view did not keep its original JSON: %s %v", data, err)
	}
	request := view.Request
	data, err := json.Marshal(request)
	if err != nil || strings.Count(string(data), `"write_scope"`) != 2 {
		t.Fatalf("request lost its write scopes: %s %v", data, err)
	}
	var again GraphRequest
	if err := json.Unmarshal(data, &again); err != nil || again.Validate() != nil ||
		!slices.Equal(again.Nodes[1].Task.WriteScope, request.Nodes[1].Task.WriteScope) {
		t.Fatalf("request round trip: %+v %v", again, err)
	}
	unscoped := request.Nodes[0].Task
	unscoped.WriteScope = nil
	if data, _ := json.Marshal(unscoped); strings.Contains(string(data), "write_scope") {
		t.Fatalf("an unscoped task sent write_scope: %s", data)
	}
	for name, scope := range map[string]string{
		"empty list":       `[]`,
		"empty entry":      `[" "]`,
		"absolute":         `["/etc"]`,
		"escapes":          `["internal/../../x"]`,
		"parent":           `[".."]`,
		"too many entries": `["` + strings.Repeat(`a","`, 32) + `a"]`,
	} {
		broken := strings.Replace(scopedGraphView, `["internal/tui"]`, scope, 1)
		if err := json.Unmarshal([]byte(broken), &GraphView{}); !errors.Is(err, ErrProtocol) {
			t.Fatalf("%s: got %v", name, err)
		}
	}
	for name, change := range map[string]func(*GraphTask){
		"without allow_write": func(task *GraphTask) { task.AllowWrite = false },
		"with delegation":     func(task *GraphTask) { task.AllowDelegate = true },
	} {
		broken := view.Request
		broken.Nodes = slices.Clone(view.Request.Nodes)
		change(&broken.Nodes[0].Task)
		if err := broken.Validate(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: got %v", name, err)
		}
	}
}

func TestDecodeCheckTree(t *testing.T) {
	sha := strings.Repeat("c", 64)
	record := func(before, after, verdict string) string {
		return `{"run_id":"C1","sequence":9,"kind":"check_tree","check_tree":{` +
			`"before":{"scope":{"paths":["."]},"workspace":"/work","complete":true,"sha256":"` + before + `","entries":[]},` +
			`"after":{"scope":{"paths":["."]},"workspace":"/work","complete":true,"sha256":"` + after + `","entries":[]},` +
			`"verdict":"` + verdict + `","later":1},"native":true}`
	}
	decode := func(text string) (CheckTree, Event, error) {
		var event Event
		if err := json.Unmarshal([]byte(text), &event); err != nil {
			t.Fatal(err)
		}
		tree, err := DecodeCheckTree(event)
		return tree, event, err
	}
	text := record(sha, strings.Repeat("d", 64), CheckTreeUndecidable)
	tree, event, err := decode(text)
	if err != nil || tree.Verdict != CheckTreeUndecidable || tree.Before.SHA256 != sha || !tree.After.Complete {
		t.Fatalf("undecidable tree: %+v %v", tree, err)
	}
	if data, err := json.Marshal(event); err != nil || string(data) != text {
		t.Fatalf("event lost its original JSON: %s %v", data, err)
	}
	if tree, _, err := decode(record(sha, sha, CheckTreeUnchanged)); err != nil || tree.Verdict != CheckTreeUnchanged {
		t.Fatalf("unchanged tree: %+v %v", tree, err)
	}
	for name, text := range map[string]string{
		"unchanged but different": record(sha, strings.Repeat("d", 64), CheckTreeUnchanged),
		"unchanged but empty":     record("", "", CheckTreeUnchanged),
		"unknown verdict":         record(sha, sha, "maybe"),
		"other kind":              strings.Replace(record(sha, sha, CheckTreeUnchanged), `"kind":"check_tree"`, `"kind":"message"`, 1),
	} {
		if _, _, err := decode(text); !errors.Is(err, ErrProtocol) {
			t.Fatalf("%s: got %v", name, err)
		}
	}
}
