package core

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPreviewArgumentsReadsAnUnfinishedObject(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{`, `{}`},
		{`{"path":"a.go",`, `{"path":"a.go"}`},
		{`{"path":"a.go","con`, `{"path":"a.go"}`},
		{`{"path":"a.go","content":"line1\nli`, `{"content":"line1\nli","path":"a.go"}`},
		{`{"path":"a.go","n":12.`, `{"path":"a.go"}`},
		{`{"argv":["go","te`, `{"argv":["go","te"]}`},
		{`{"x":"a\`, `{"x":"a"}`},
		{`{"x":"b\u00`, `{"x":"b"}`},
		{`{"x":"say \"hi`, `{"x":"say \"hi"}`},
		{`{"edits":[{"old":"a","new":"b"},{"old":"c`, `{"edits":[{"new":"b","old":"a"},{"old":"c"}]}`},
		{`{"ok":tr`, `{}`},
	} {
		got, truncated, ok := previewArguments(tc.raw)
		if !ok || truncated || string(got) != tc.want {
			t.Errorf("%s: got %s ok=%v truncated=%v, want %s", tc.raw, got, ok, truncated, tc.want)
		}
	}
	for _, raw := range []string{``, `[1,`, `"text`} {
		if got, _, ok := previewArguments(raw); ok {
			t.Errorf("%q previewed as %s", raw, got)
		}
	}
	long := strings.Repeat("가", 2000) + "end"
	got, truncated, ok := previewArguments(`{"content":"` + long)
	var value struct{ Content string }
	if !ok || !truncated || json.Unmarshal(got, &value) != nil || len(value.Content) > previewStringLimit ||
		!strings.HasSuffix(value.Content, "end") || !utf8.ValidString(value.Content) {
		t.Fatalf("long string preview %d bytes, truncated=%v ok=%v", len(value.Content), truncated, ok)
	}
}
