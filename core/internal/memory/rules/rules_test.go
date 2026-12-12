package rules

import (
	"errors"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/runstate"
)

func TestKeptFieldsLocateOrName(t *testing.T) {
	kept := []string{"/redaction/sha256", "/run_id", "/time", "/run/request/workspace", "/run/session_id", "/run/parent_run_id",
		"/run/created_at", "/kind", "/message/role", "/message/tool_calls/0/id", "/message/tool_calls/0/name",
		"/message/tool_calls/0/arguments/path", "/checkpoint/source_sha256", "/mutation/key", "/instruction_files/2", "/run/request/provider"}
	masked := []string{"/run/request/prompt", "/message/content", "/instruction/text", "/answer/choices/0", "/answer/text",
		"/session_label/label", "/memory/entries/0/content", "/message/tool_calls/0/arguments/content", "/browser_action/url"}
	for _, path := range kept {
		if !Kept(path) {
			t.Errorf("%s would be masked", path)
		}
	}
	for _, path := range masked {
		if Kept(path) {
			t.Errorf("%s would be kept", path)
		}
	}
}

func TestExtraction(t *testing.T) {
	ref := EventReference{"r", 1}
	for _, tc := range []struct {
		name  string
		value Extraction
		valid bool
	}{
		{"valid", Extraction{"s", []EventReference{ref}}, true}, {"bad session", Extraction{"/", []EventReference{ref}}, false}, {"empty", Extraction{SessionID: "s"}, false}, {"duplicate", Extraction{"s", []EventReference{ref, ref}}, false}, {"missing cursor", Extraction{"s", []EventReference{{RunID: "r"}}}, false}, {"over limit", Extraction{"s", make([]EventReference, MaxMemorySourceBatch+1)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.value.Validate()
			if (err == nil) != tc.valid || err != nil && !errors.Is(err, runstate.ErrInvalid) {
				t.Fatalf("Validate: %v", err)
			}
		})
	}
	x := Extraction{"s", []EventReference{ref}}
	x.Clone().Sources[0].Sequence = 2
	if x.Sources[0] != ref || (*Extraction)(nil).Clone() != nil {
		t.Fatal("clone changed source or nil")
	}
}
func TestRuneRanges(t *testing.T) {
	for _, tc := range []struct {
		text, needle string
		want         [][2]int
	}{{"한ab한ab", "한a", [][2]int{{0, 2}, {3, 5}}}, {"aaa", "aa", [][2]int{{0, 2}}}, {"abc", "", nil}} {
		got := Occurrences(tc.text, tc.needle)
		if !slices.Equal(got, tc.want) {
			t.Errorf("occurrences %q: %v", tc.text, got)
		}
		for _, r := range got {
			if text, ok := SpanText(tc.text, r[0], r[1]); !ok || text != tc.needle {
				t.Errorf("span %v: %q", r, text)
			}
		}
	}
	ranges := MergeRanges([][2]int{{3, 4}, {0, 1}, {1, 2}, {3, 3}, {1, 2}})
	if !slices.Equal(ranges, [][2]int{{0, 2}, {3, 4}}) {
		t.Fatal(ranges)
	}
	if got := Unmasked("XX 한", ranges, 'X'); !slices.Equal(got, [][2]int{{3, 4}}) {
		t.Fatal(got)
	}
	for _, r := range [][2]int{{-1, 1}, {1, 1}, {0, 5}} {
		if _, ok := SpanText("한", r[0], r[1]); ok {
			t.Fatal(r)
		}
	}
}
func TestPointers(t *testing.T) {
	doc := map[string]any{"~/": []any{"before", 42}}
	var visited []string
	WalkStrings(doc, "", func(path, value string) {
		visited = append(visited, path)
		if value != "before" || !UpdatePointer(doc, path, func(string) string { return "after" }) {
			t.Fatal(path, value)
		}
	})
	if !slices.Equal(visited, []string{"/~0~1/0"}) || doc["~/"].([]any)[0] != "after" {
		t.Fatal(doc, visited)
	}
	for _, path := range []string{"/~0~1/-1", "/~0~1/1", "/missing/0"} {
		if UpdatePointer(doc, path, func(s string) string { return s }) {
			t.Fatal(path)
		}
	}
	for _, tc := range []struct {
		path string
		want bool
	}{{"/memory/entries/2/content", true}, {"/memory/entries/2/metadata/sources/0/quote", true}, {"/memory/entries/1/content", false}, {"/memory/entries/2/metadata/uid", false}} {
		if ProjectedText(tc.path, map[int]bool{2: true}) != tc.want {
			t.Fatal(tc.path)
		}
	}
}
