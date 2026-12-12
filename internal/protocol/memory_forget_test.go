package protocol

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func memoryBlock(body string) string {
	return "잊었습니다.\n\n" + MemoryRequestFence + "\n" + body + "\n```\n"
}

func TestParseMemoryRequests(t *testing.T) {
	requests, found, err := ParseMemoryRequests(memoryBlock(`{"version":1,"requests":[` +
		`{"op":"forget","scope":"workspace","name":"fact-staging-host"},{"op":"restore","scope":"user","name":"preference-tabs"},` +
		`{"op":"erase","scope":"workspace","name":"fact-staging-host"},{"op":"forget","quote":"다음 주까지"}]}`))
	want := []MemoryRequest{{Op: "forget", Scope: "workspace", Name: "fact-staging-host"}, {Op: "restore", Scope: "user", Name: "preference-tabs"},
		{Op: "erase", Scope: "workspace", Name: "fact-staging-host"}, {Op: "forget", Quote: "다음 주까지"}}
	if err != nil || !found || len(requests) != len(want) {
		t.Fatalf("valid block: %v %v %+v", found, err, requests)
	}
	for i := range want {
		if requests[i] != want[i] {
			t.Fatalf("request %d: %+v, want %+v", i, requests[i], want[i])
		}
	}

	if requests, found, err := ParseMemoryRequests("잊었습니다. 다시 기억하려면 말씀하세요."); err != nil || found || requests != nil {
		t.Fatalf("absent block: %v %v %+v", found, err, requests)
	}

	for name, text := range map[string]string{
		"not JSON":       memoryBlock(`{"version":1,"requests":[`),
		"unknown field":  memoryBlock(`{"version":1,"requests":[{"op":"forget","scope":"user","name":"fact-x","why":"asked"}]}`),
		"unknown op":     memoryBlock(`{"version":1,"requests":[{"op":"delete","scope":"user","name":"fact-x"}]}`),
		"version":        memoryBlock(`{"version":2,"requests":[{"op":"forget","scope":"user","name":"fact-x"}]}`),
		"no requests":    memoryBlock(`{"version":1,"requests":[]}`),
		"two objects":    memoryBlock(`{"version":1,"requests":[{"op":"forget","scope":"user","name":"fact-x"}]} {}`),
		"unfinished":     "text\n" + MemoryRequestFence + "\n{}",
		"two blocks":     memoryBlock(`{}`) + memoryBlock(`{}`),
		"over the limit": memoryBlock(`{"version":1,"requests":[` + strings.Repeat(`{"op":"forget","scope":"user","name":"fact-x"},`, MaxMemoryRequests) + `{"op":"forget","scope":"user","name":"fact-x"}]}`),
	} {
		if _, found, err := ParseMemoryRequests(text); !found || !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: found %v, err %v", name, found, err)
		}
	}
}

func TestApplicationInstructionsCarryTheMemoryRequestBlock(t *testing.T) {
	for name, text := range map[string]string{"plan": ApplicationInstructions("plan"), "build": ApplicationInstructions("work"),
		"agent plan": AgentPlanInstructions()} {
		if strings.Count(text, MemoryRequestInstructions) != 1 {
			t.Errorf("%s instructions do not carry the memory request paragraph once", name)
		}
	}
	if !strings.Contains(MemoryRequestInstructions, MemoryRequestFence) || !strings.Contains(MemoryRequestInstructions, memoryRequestExample) {
		t.Fatal("the paragraph does not show the fence and its example")
	}
	if requests, found, err := ParseMemoryRequests(memoryBlock(memoryRequestExample)); err != nil || !found || len(requests) != 1 {
		t.Fatalf("the instructed example does not parse: %v %v %+v", found, err, requests)
	}
}

func TestMemoryRequestResultLine(t *testing.T) {
	for _, tc := range []struct {
		result MemoryRequestResult
		want   string
	}{
		{MemoryRequestResult{Retracted: 1, Restored: 1}, "memory retracted 1 · restored 1"},
		{MemoryRequestResult{Retracted: 2}, "memory retracted 2"},
		{MemoryRequestResult{Restored: 1, Skipped: []string{"forget user fact-x: no record of that name"}}, "memory restored 1"},
		{MemoryRequestResult{Erasures: []MemoryErasureScope{{SHA256: strings.Repeat("a", 64)}}}, ""},
		{MemoryRequestResult{}, ""},
	} {
		if got := tc.result.Line(); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.result, got, tc.want)
		}
	}
}

func TestMemoryForgetResponsesPreserveUnknownFields(t *testing.T) {
	const scope = `{"records":[{"scope":"user","id":"fact-x","type":"fact","revisions":[3,4]}],"events":[],` +
		`"sha256":"` + "5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f5d0f" + `","token":"t.1","future":{"x":1}}`
	var decoded MemoryErasureScope
	if err := json.Unmarshal([]byte(scope), &decoded); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(decoded)
	if err != nil || string(raw) != scope || decoded.Keys()[0] != (MemoryKey{Scope: "user", ID: "fact-x"}) {
		t.Fatalf("scope lost its original bytes: %s %v", raw, err)
	}
	if err := json.Unmarshal([]byte(`{"records":[],"events":[],"sha256":"x"}`), &decoded); !errors.Is(err, ErrProtocol) {
		t.Fatalf("an empty scope was accepted: %v", err)
	}
}
