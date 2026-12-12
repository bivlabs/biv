package protocol

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestMemoryBundleEventDecodesAndKeepsItsOriginal(t *testing.T) {
	raw := `{"sequence":3,"run_id":"R7K2QX","kind":"memory_bundle","bundle":{"point":"reused","from":{"run_id":"R7K2QW","sequence":9},` +
		`"scope":"all","types":["intent","boundary","agreement","preference"],"caller":"owner","revision":41,"sha256":"4afd","bytes":678,` +
		`"entries":[{"scope":"user","id":"boundary-draft-files","revision":1,"type":"boundary"}],` +
		`"budgets":[{"group":"agreement","limit":12288,"bytes":12100,"loaded":9,"left_out":2}],` +
		`"overflow":[{"scope":"user","id":"agreement-raw-json","revision":7,"reason":"budget"}],"consolidation_needed":true,` +
		`"excluded":[{"scope":"user","id":"preference-tables","revision":7,"reason":"held"}],"native":9007199254740993}}`
	var event Event
	if err := json.Unmarshal([]byte(raw), &event); err != nil {
		t.Fatal(err)
	}
	bundle, err := event.MemoryBundle()
	if err != nil || bundle.Point != "reused" || bundle.From == nil || bundle.From.Sequence != 9 || len(bundle.Entries) != 1 ||
		bundle.Entries[0].Type != "boundary" || bundle.Budgets[0].LeftOut != 2 || !bundle.ConsolidationNeeded ||
		len(bundle.Overflow) != 1 || bundle.Overflow[0].Reason != "budget" || bundle.Excluded[0].Reason != "held" {
		t.Fatalf("bundle %+v: %v", bundle, err)
	}
	if kept, err := json.Marshal(event); err != nil || string(kept) != raw {
		t.Fatalf("the event lost its original JSON: %s %v", kept, err)
	}
	var other Event
	if err := json.Unmarshal([]byte(`{"sequence":4,"run_id":"R7K2QX","kind":"message"}`), &other); err != nil {
		t.Fatal(err)
	}
	if bundle, err := other.MemoryBundle(); bundle != nil || err != nil {
		t.Fatalf("another kind decoded a bundle: %+v %v", bundle, err)
	}
	var empty Event
	if err := json.Unmarshal([]byte(`{"sequence":5,"run_id":"R7K2QX","kind":"memory_bundle"}`), &empty); err != nil {
		t.Fatal(err)
	}
	if _, err := empty.MemoryBundle(); !errors.Is(err, ErrProtocol) {
		t.Fatalf("a memory_bundle event without its bundle: %v", err)
	}
}

func TestMemoryGateReplyIsBoundToItsPointAndText(t *testing.T) {
	text := "Decision-point memory (gate owner_note)\n"
	gate := MemoryGate{Point: GateOwnerNote, Text: text, Bytes: len(text),
		SHA256: "4c1c1f9c6e1a0fc6a0f3b8c1c9f8b0e6a7b6b8e3c1d1d0a3c0c8b9e5d7f1a2b3"}
	if err := gate.Check(GateOwnerNote); !errors.Is(err, ErrProtocol) {
		t.Fatalf("a wrong digest was accepted: %v", err)
	}
	empty := MemoryGate{Point: GateOwnerNote}
	if err := empty.Check(GateOwnerNote); err != nil {
		t.Fatalf("an empty restatement was refused: %v", err)
	}
	if err := empty.Check(GatePlanAgreement); !errors.Is(err, ErrProtocol) {
		t.Fatalf("a reply for another point was accepted: %v", err)
	}
	long := strings.Repeat("x", MemoryGateMaxBytes+1)
	if err := (MemoryGate{Point: GateOwnerNote, Text: long, Bytes: len(long)}).Check(GateOwnerNote); !errors.Is(err, ErrProtocol) {
		t.Fatalf("an unbounded restatement was accepted: %v", err)
	}
}

func TestMemoryGateEventKeepsEveryJSONField(t *testing.T) {
	raw := `{"sequence":47,"run_id":"R7K2QX","kind":"memory_gate","time":"2026-11-18T09:12:05Z",` +
		`"message":{"role":"user","content":"Decision-point memory (gate after_compaction; …)"},` +
		`"gate":{"point":"after_compaction","text":"","sha256":"4c0d","bytes":512,` +
		`"project_intents":[{"scope":"workspace","id":"intent-memory-scope","revision":12,"in_prefix":true}],` +
		`"boundaries":[{"scope":"user","id":"boundary-draft-files","revision":4}],"future":"kept"}}`
	var event Event
	if err := json.Unmarshal([]byte(raw), &event); err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Gate *MemoryGate `json:"gate"`
	}
	rawEvent, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawEvent, &payload); err != nil || payload.Gate == nil {
		t.Fatalf("gate decode failed: %v", err)
	}
	if payload.Gate.Point != "after_compaction" || len(payload.Gate.ProjectIntents) != 1 || len(payload.Gate.Boundaries) != 1 {
		t.Fatalf("unexpected gate: %+v", payload.Gate)
	}
	keptGate, err := json.Marshal(payload.Gate)
	if err != nil || !strings.Contains(string(keptGate), `"future":"kept"`) {
		t.Fatalf("MemoryGate dropped unknown field: %s %v", keptGate, err)
	}
	if string(rawEvent) != raw {
		t.Fatalf("Event dropped original JSON:\ngot:  %s\nwant: %s", rawEvent, raw)
	}
}

func TestARunsMemoryGateNeedsAPolicyPointAndAMemoryScope(t *testing.T) {
	base := Request{RequestID: "r1", Provider: "openai", Auth: "oauth", Model: "m", Prompt: "Go on",
		Workspace: "/work", Mode: "plan", MaxTurns: 4, MaxTokens: 4096, Timeout: 60, MemoryScope: "workspace"}
	for _, point := range []string{GatePlanAgreement, GateDetourReturn, GateScopeCheck, GateIntentComparison} {
		r := base
		r.MemoryGate = &RunMemoryGate{Point: point}
		if err := r.Validate(); err != nil {
			t.Errorf("%s was refused: %v", point, err)
		}
		r.MemoryScope = ""
		if err := r.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s without a memory scope was not refused: %v", point, err)
		}
	}
	for _, point := range []string{GateOwnerNote, "acceptance", ""} {
		r := base
		r.MemoryGate = &RunMemoryGate{Point: point}
		if err := r.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("point %q was not refused: %v", point, err)
		}
	}
	data, err := json.Marshal(base)
	if err != nil || strings.Contains(string(data), "memory_gate") {
		t.Fatalf("a request without a gate sent memory_gate: %s %v", data, err)
	}
}

func TestDecodeMemoryGateGraphReadsTheRestatedGraphAndKeepsTheEvent(t *testing.T) {
	gate := `"message":{"role":"user","content":"Decision-point memory (gate detour_return)"},` +
		`"gate":{"point":"detour_return","text":"","sha256":"","bytes":0,"project_intents":[],"boundaries":[]}`
	raw := `{"sequence":23,"run_id":"R7K2QX","kind":"memory_gate",` + gate +
		`,"graph_progress":{"graph_id":"G1","state":"completed","native":9007199254740993},"native":9007199254740993}`
	var event Event
	if err := json.Unmarshal([]byte(raw), &event); err != nil {
		t.Fatal(err)
	}
	got, err := DecodeMemoryGateGraph(event)
	if err != nil || got != (MemoryGateGraph{GraphID: "G1", State: "completed"}) {
		t.Fatalf("decoded %+v %v", got, err)
	}
	if out, err := json.Marshal(event); err != nil || string(out) != raw {
		t.Fatalf("the event lost members: %s %v", out, err)
	}
	for name, raw := range map[string]string{
		"policy point":  `{"sequence":1,"run_id":"R7K2QX","kind":"memory_gate",` + gate + `}`,
		"other kind":    `{"sequence":1,"run_id":"R7K2QX","kind":"graph_progress","graph_progress":{"graph_id":"G1","state":"completed"}}`,
		"unknown state": `{"sequence":1,"run_id":"R7K2QX","kind":"memory_gate",` + gate + `,"graph_progress":{"graph_id":"G1","state":"ended"}}`,
		"invalid graph": `{"sequence":1,"run_id":"R7K2QX","kind":"memory_gate",` + gate + `,"graph_progress":{"graph_id":"","state":"completed"}}`,
	} {
		var event Event
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeMemoryGateGraph(event); !errors.Is(err, ErrProtocol) {
			t.Errorf("%s: decoded a graph: %v", name, err)
		}
	}
}
