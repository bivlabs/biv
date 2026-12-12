package cli

import (
	"io"
	"strings"
	"testing"
)

func CodeChecksLine(lang, state, language string) string {
	return codeChecksLine(lang, state, language)
}

func TestCodeChecksHasALineForEveryStateItSays(t *testing.T) {
	said := map[string][]string{
		"go": {"before", "installed", "failed", "needs_tool"}, "python": {"before", "installed", "failed", "needs_tool"},
		"typescript": {"before", "installed", "failed", "needs_tool"},
		"rust":       {"not_managed"}, "c": {"not_managed"}, "swift": {"not_managed"},
	}
	for _, marker := range codeChecksMarkers {
		states, ok := said[marker.language]
		if !ok {
			t.Fatal(marker.language)
		}
		for _, state := range states {
			for _, lang := range []string{"en", "ko"} {
				if line := codeChecksLine(lang, state, marker.language); line == "" || strings.Contains(line, "%!") {
					t.Fatalf("%s %s %s: %q", lang, state, marker.language, line)
				}
			}
		}
	}
}

func TestSetupCodeChecksIsNotRunForSignInOnly(t *testing.T) {
	r := newSetupReceipt()
	if err := setupCodeChecks(setupEnv{ctx: t.Context(), signInOnly: true, talk: &setupTalk{out: io.Discard}, report: &r}); err != nil ||
		r.Components["code-checks"] != (setupComponent{State: "unchecked"}) || r.Next != "" {
		t.Fatal(r, err)
	}
}
