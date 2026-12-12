package hooks

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func equalJSON(a json.RawMessage, b string) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal([]byte(b), &y) == nil && reflect.DeepEqual(x, y)
}

func TestSharedViewAndRoundTrip(t *testing.T) {
	for _, tc := range []struct{ tool, name, native, shared string }{
		{"run_command", "Bash", `{"argv":["printf","%s","it's $5","", "line\nbreak"],"timeout_seconds":2,"observe":{"paths":["a"]}}`,
			`{"command":"printf %s 'it'\\''s $5' '' 'line\nbreak'","timeout":2000}`},
		{"read_file", "Read", `{"path":"report.pdf","pages":"2"}`, `{"file_path":"report.pdf","pages":"2"}`},
		{"write_file", "Write", `{"path":"a","content":"b"}`, `{"file_path":"a","content":"b"}`},
		{"edit_file", "Edit", `{"path":"a","old":"b","new":"c"}`, `{"file_path":"a","old_string":"b","new_string":"c"}`},
		{"mcp__calendar__list", "mcp__calendar__list", `{"biv_native":false,"page":2}`, `{"biv_native":false,"page":2}`},
		{"read_file", "Read", `{"path":"a","offset_bytes":50}`, `{"biv_native":true,"path":"a","offset_bytes":50}`},
		{"search", "search", `{"pattern":"literal"}`, `{"biv_native":true,"pattern":"literal"}`},
		{"custom", "custom", `{"biv_native":"original","value":7}`, `{"biv_native":true,"value":7}`},
		{"run_command", "Bash", `{"argv":null,"observe":{"paths":["x"]}}`, `{"argv":null,"biv_native":true}`},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			m, err := MapTool(tc.tool, json.RawMessage(tc.native))
			if err != nil || m.Name != tc.name || !equalJSON(m.Input, tc.shared) {
				t.Fatal(m.Name, string(m.Input), err)
			}
			name, got, err := m.Restore(m.Input)
			if err != nil || name != tc.tool || !equalJSON(got, tc.native) {
				t.Fatal(name, string(got), err)
			}
		})
	}
}

func TestRewriteIsLiteralAndCannotReplaceObservation(t *testing.T) {
	m, err := MapTool("run_command", json.RawMessage(`{"argv":["cat","old"],"observe":{"paths":["original"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	_, got, err := m.Restore(json.RawMessage(`{"command":"cat \"new file\" a\\ b '$HOME'","timeout":1000}`))
	if err != nil || !equalJSON(got, `{"argv":["cat","new file","a b","$HOME"],"observe":{"paths":["original"]},"timeout_seconds":1}`) {
		t.Fatal(string(got), err)
	}
	for _, bad := range []string{`{"command":"cat | sort"}`, `{"command":"echo $(x)"}`, `{"command":"echo 'x"}`, `{"command":"a","timeout":999}`, `{"command":"ls","observe":{}}`, `{"command":"a","command":"b"}`} {
		if _, _, err := m.Restore(json.RawMessage(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	words := []string{"x", "", `a\b`, "\"", "'", "~", "#", "*", "$", "\t", "\n", "\\\n", "한국어", "if", "a;b", "a=b"}
	var q []string
	for _, w := range words {
		q = append(q, quoteWord(w))
	}
	args, err := splitCommand(strings.Join(q, " "))
	if err != nil || !reflect.DeepEqual(args, words) {
		t.Fatal(args, err)
	}
}
