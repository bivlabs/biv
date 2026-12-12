package core

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/goals/progress"
)

func TestFirstErrorLineNamesTheFailure(t *testing.T) {
	for _, tc := range []struct{ name, output, want string }{
		{"go test", "=== RUN   TestSum\n--- FAIL: TestSum (0.00s)\n    sum_test.go:12: got 1, want 2\nFAIL\nFAIL\texample/sum\t0.01s\n", "sum_test.go:12: got 1, want 2"},
		{"go build", "# example/sum\n./sum.go:3:2: undefined: total\n", "./sum.go:3:2: undefined: total"},
		{"python", "Traceback (most recent call last):\n  File \"x.py\", line 1, in <module>\n    print(y)\nNameError: name 'y' is not defined\n", "NameError: name 'y' is not defined"},
		{"colour", "\x1b[31merror:\x1b[0m could not resolve host\n", "error: could not resolve host"},
		{"no error word", "checking\nstill checking\n", "still checking"},
		{"summary only", "ok\nFAIL\n", "FAIL"},
		{"empty", "", ""},
	} {
		if got := progress.FirstErrorLine([]byte(tc.output)); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	long := progress.FirstErrorLine([]byte(strings.Repeat("é", 300) + " error\n"))
	if utf8.RuneCountInString(long) != 240 || !strings.HasSuffix(long, "…") {
		t.Fatalf("a long line was not cut to 240 characters: %d", utf8.RuneCountInString(long))
	}
}
