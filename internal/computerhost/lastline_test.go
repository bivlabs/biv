package computerhost

import (
	"strings"
	"testing"
)

func TestLastLineKeepsTheLastLineBounded(t *testing.T) {
	long := strings.Repeat("a", lineLimit-1) + "가"
	for _, tc := range []struct {
		name   string
		pieces []string
		want   string
	}{
		{"nothing", nil, ""},
		{"blank lines", []string{"\n \n\r\n"}, ""},
		{"one line", []string{"no pipe on fd 3\n"}, "no pipe on fd 3"},
		{"the last of several", []string{"first\nsecond\n", "\n"}, "second"},
		{"unfinished", []string{"first\nsec", "ond"}, "second"},
		{"crlf", []string{"windows\r\n"}, "windows"},
		{"split across writes", []string{"a reason ", "in ", "three\n"}, "a reason in three"},
		{"too long", []string{long + "tail\n"}, strings.Repeat("a", lineLimit-1)},
		{"a long line then a short one", []string{strings.Repeat("b", 4*lineLimit) + "\nshort\n"}, "short"},
	} {
		var l lastLine
		for _, piece := range tc.pieces {
			if n, err := l.Write([]byte(piece)); n != len(piece) || err != nil {
				t.Fatalf("%s: wrote %d of %d, %v", tc.name, n, len(piece), err)
			}
		}
		if got := l.String(); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
		if len(l.cur) > lineLimit || len(l.last) > lineLimit {
			t.Errorf("%s: kept %d and %d bytes", tc.name, len(l.cur), len(l.last))
		}
	}
}
