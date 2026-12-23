package present

import (
	"regexp"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/protocol"
)

var legacyApprovalDoing = []phrase{
	outbound,
	irreversible,
}

func checkFixtureDisplay(t *testing.T, d protocol.Display) {
	t.Helper()
	if err := CheckDisplay(d); err != nil {
		t.Fatal(err)
	}
	for _, key := range legacyApprovalDoing {
		if d == en[key] || d == ko[key] {
			d.Doing = ""
			break
		}
	}
	if err := CheckDisplayWidth(d); err != nil {
		t.Errorf("%v: %+v", err, d)
	}
}

func TestEveryPhrase(t *testing.T) {
	for lang, table := range map[Lang]phrases{English: en, Korean: ko} {
		for id, d := range table {
			if d == (protocol.Display{}) {
				t.Errorf("%s phrase %d is missing", lang, id)
			}
			checkFixtureDisplay(t, d)
			text := strings.ReplaceAll(d.Title+d.Doing+d.Done+d.Summary+d.Next, "Biv", "")
			if phrase(id) == desktopOpen || phrase(id) == desktopLook || phrase(id) == sweepUntried {
				text = strings.ReplaceAll(strings.ReplaceAll(text, "PC 화면", "화면"), "PC와", "와")
			}
			if phrase(id) == claudeCodeTooOld {
				text = strings.ReplaceAll(text, "Claude Code", "")
			}
			if lang == Korean && regexp.MustCompile(`[A-Za-z]`).MatchString(text) {
				t.Errorf("English in Korean phrase %d", id)
			}
		}
	}
}

func TestDisplayWidth(t *testing.T) {
	for _, tc := range []struct {
		field       string
		limit       int
		makeDisplay func(string) protocol.Display
	}{
		{"title", 48, func(s string) protocol.Display { return protocol.Display{Title: s} }},
		{"doing", 60, func(s string) protocol.Display { return protocol.Display{Doing: s} }},
		{"done", 60, func(s string) protocol.Display { return protocol.Display{Done: s} }},
		{"summary", 88, func(s string) protocol.Display { return protocol.Display{Summary: s} }},
		{"next", 88, func(s string) protocol.Display { return protocol.Display{Next: s} }},
	} {
		t.Run(tc.field, func(t *testing.T) {
			line := strings.Repeat("가", tc.limit/2-2) + "界" + "Ａ"
			s := line
			if tc.field == "summary" {
				s = strings.Join([]string{line, line, line}, "\n")
			}
			if err := CheckDisplayWidth(tc.makeDisplay(s)); err != nil {
				t.Fatal(err)
			}
			for _, bad := range []string{s + "a", s + "\nx", line + "\rx"} {
				if err := CheckDisplayWidth(tc.makeDisplay(bad)); err == nil {
					t.Errorf("accepted %q", bad)
				}
			}
		})
	}
}

func TestDisplayBoundary(t *testing.T) {
	for _, word := range strings.Fields("RECCE BUILD FRAGORD AO REACHBACK SITUATION MISSION EXECUTION SUSTAINMENT TASK PHASE ASSESS ACCOMPLISHED AAR PASS FAIL BLOCKED UNVERIFIED") {
		if err := CheckDisplay(protocol.Display{Title: "Mode: " + word + "."}); err == nil {
			t.Errorf("accepted reserved word %s", word)
		}
	}
	for _, d := range []protocol.Display{
		{Doing: "run: 01ARZ3NDEKTSV4RRFFQ69G5FAV."},
		{Done: "run: ABCDEFGHIJKLMNOPQRSTUVWXYZ."},
		{Summary: strings.Repeat("deadbeef", 8)},
		{Next: " \n{\"state\":\"running\"}"},
		{Title: "  &{ID:1}"},
		{Title: `core.Run{ID:"1"}`},
		{Title: `["one","two"]`},
	} {
		if err := CheckDisplay(d); err == nil {
			t.Errorf("accepted %+v", d)
		}
	}
	for _, text := range []string{"Build a house", "BYPASS", "TASKS", "foo_PASS", "[optional]", "See {details}.",
		strings.Repeat("A", 25), strings.Repeat("A", 27), strings.Repeat("a", 26), "01I" + strings.Repeat("A", 23)} {
		if err := CheckDisplay(protocol.Display{Title: text}); err != nil {
			t.Errorf("%q: %v", text, err)
		}
	}
}
