package protocol

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestTurnOptionsWire(t *testing.T) {
	const legacy = `{"request_key":"k","thread":"t","text":"x"}`
	data, err := json.Marshal(TurnStartParams{RequestKey: "k", Thread: "t", Text: "x"})
	if err != nil || string(data) != legacy {
		t.Fatalf("without options: got %s, want %s, err=%v", data, legacy, err)
	}
	for _, tc := range []struct {
		wire    string
		present bool
		off     []string
	}{
		{legacy, false, nil},
		{`{"request_key":"k","thread":"t","text":"x","options":{}}`, true, nil},
		{`{"request_key":"k","thread":"t","text":"x","options":{"skills_off":["pack/a","pack/b"]}}`, true, []string{"pack/a", "pack/b"}},
	} {
		var q TurnStartParams
		if err := json.Unmarshal([]byte(tc.wire), &q); err != nil {
			t.Fatal(err)
		}
		if (q.Options != nil) != tc.present || q.Options != nil && !slices.Equal(q.Options.SkillsOff, tc.off) {
			t.Fatalf("%s: options %+v", tc.wire, q.Options)
		}
		data, err := json.Marshal(q)
		if err != nil || string(data) != tc.wire {
			t.Fatalf("round trip: got %s, want %s, err=%v", data, tc.wire, err)
		}
	}
}

func TestTurnToolsOffWire(t *testing.T) {
	const wire = `{"tools_off":["changes","web"]}`
	var o TurnOptions
	if err := json.Unmarshal([]byte(wire), &o); err != nil || !slices.Equal(o.ToolsOff, []string{ToolGroupChanges, ToolGroupWeb}) {
		t.Fatalf("%+v %v", o, err)
	}
	if data, err := json.Marshal(o); err != nil || string(data) != wire {
		t.Fatalf("round trip: got %s, err=%v", data, err)
	}
	if data, err := json.Marshal(TurnOptions{SkillsOff: []string{"pack/a"}}); err != nil || string(data) != `{"skills_off":["pack/a"]}` {
		t.Fatalf("without groups: got %s, err=%v", data, err)
	}
	for group, valid := range map[string]bool{"changes": true, "browser": true, "web": true, "outside": true, "": false, "Web": false, "tools": false} {
		if ToolGroup(group) != valid {
			t.Fatalf("ToolGroup(%q) = %t", group, !valid)
		}
	}
}

func TestTurnModeWire(t *testing.T) {
	for wire, mode := range map[string]string{`{"mode":"plan"}`: TurnModePlan, `{"mode":"go"}`: TurnModeGo,
		`{"tools_off":["web"]}`: ""} {
		var o TurnOptions
		if err := json.Unmarshal([]byte(wire), &o); err != nil || o.Mode != mode {
			t.Fatalf("%s: %+v %v", wire, o, err)
		}
		if data, err := json.Marshal(o); err != nil || string(data) != wire {
			t.Fatalf("round trip: got %s, want %s, err=%v", data, wire, err)
		}
	}
}

func TestTurnInstructionWire(t *testing.T) {
	const wire = `{"mode":"plan","instruction":"run the linter"}`
	var o TurnOptions
	if err := json.Unmarshal([]byte(wire), &o); err != nil || o.Instruction != "run the linter" || o.Mode != TurnModePlan {
		t.Fatalf("%+v %v", o, err)
	}
	if data, err := json.Marshal(o); err != nil || string(data) != wire {
		t.Fatalf("round trip: got %s, err=%v", data, err)
	}
	if data, err := json.Marshal(TurnOptions{Mode: TurnModePlan}); err != nil || string(data) != `{"mode":"plan"}` {
		t.Fatalf("without an instruction: got %s, err=%v", data, err)
	}
	longest := strings.Repeat("가", MaxTurnInstruction)
	for s, valid := range map[string]bool{"run the linter": true, longest: true, longest + "a": false, "": false,
		" run": false, "run ": false, "two\nlines": false, "tab\there": false, "\xff": false} {
		if ValidTurnInstruction(s) != valid {
			t.Fatalf("ValidTurnInstruction(%q) = %t", s, !valid)
		}
	}
}

func TestTurnExecutionPathWire(t *testing.T) {
	if data, err := json.Marshal(TurnOptions{SkillsOff: []string{"pack/a"}}); err != nil || string(data) != `{"skills_off":["pack/a"]}` {
		t.Fatalf("without a path: got %s, err=%v", data, err)
	}
	for wire, want := range map[string]*string{`{}`: nil, `{"execution_path":""}`: new(""),
		`{"execution_path":"/term/bin:/usr/bin"}`: new("/term/bin:/usr/bin")} {
		var o TurnOptions
		if err := json.Unmarshal([]byte(wire), &o); err != nil || (o.ExecutionPath == nil) != (want == nil) ||
			want != nil && *o.ExecutionPath != *want {
			t.Fatalf("%s: %+v %v", wire, o.ExecutionPath, err)
		}
		if data, err := json.Marshal(o); err != nil || string(data) != wire {
			t.Fatalf("round trip: got %s, want %s, err=%v", data, wire, err)
		}
	}
	longest := strings.Repeat("/a", MaxExecutionPath/2)
	for s, valid := range map[string]bool{"": true, "/usr/bin:/bin": true, longest: true, longest + "/": false,
		"/bin\n/usr/bin": false, "/bin\r": false, "/bin\x00": false} {
		if ValidExecutionPath(s) != valid {
			t.Fatalf("ValidExecutionPath(%d bytes) = %t", len(s), !valid)
		}
	}
}

func TestTurnToolOptionsWire(t *testing.T) {
	for _, tc := range []struct {
		wire  string
		tools []string
		none  bool
	}{
		{`{"tools":["read_file","mcp__svc__lookup"]}`, []string{"read_file", "mcp__svc__lookup"}, false},
		{`{"no_tools":true}`, nil, true},
		{`{"skills_off":["pack/a"]}`, nil, false},
	} {
		var o TurnOptions
		if err := json.Unmarshal([]byte(tc.wire), &o); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(o.Tools, tc.tools) || o.NoTools != tc.none {
			t.Fatalf("%s: %+v", tc.wire, o)
		}
		if data, err := json.Marshal(o); err != nil || string(data) != tc.wire {
			t.Fatalf("round trip: got %s, want %s, err=%v", data, tc.wire, err)
		}
	}
	const receipt = `{"outcome":"done"}`
	if data, err := json.Marshal(TurnReceipt{RunReceipt: RunReceipt{Outcome: RunDone}}); err != nil || string(data) != receipt {
		t.Fatalf("receipt without tools: got %s, err=%v", data, err)
	}
	for name, valid := range map[string]bool{"read_file": true, "mcp__svc-1__Look_up": true, "": false, "read file": false,
		"read,file": false, "é": false, "a234567890123456789012345678901234567890123456789012345678901234": true,
		"a2345678901234567890123456789012345678901234567890123456789012345": false} {
		if ValidToolName(name) != valid {
			t.Fatalf("ValidToolName(%q) = %t", name, !valid)
		}
	}
}
