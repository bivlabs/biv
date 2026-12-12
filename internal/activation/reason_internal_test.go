package activation

import (
	"strings"
	"testing"
)

func TestBivCoresReasonIsItsLastLineShortAndWithoutKeys(t *testing.T) {
	long := strings.Repeat("word ", 60)
	for _, tc := range []struct{ stderr, want string }{
		{"", ""},
		{"first\nbiv-core: the last line\n\n", "the last line"},
		{long, string([]rune(strings.TrimSpace(long))[:200]) + "…"},
		{"biv-core: key c2stUFJJVkFURS0wMTIzNDU2Nzg5YWJjZGVm at /very/long/path/to/the/folder", "key [hidden] at /very/long/path/to/the/folder"},
	} {
		if got := bivCoreReason(tc.stderr); got != tc.want {
			t.Errorf("%q: %q, want %q", tc.stderr, got, tc.want)
		}
	}
	if got := (&SetupError{}).Error(); got != "Biv Core setup did not complete" {
		t.Errorf("no reason: %q", got)
	}
}
