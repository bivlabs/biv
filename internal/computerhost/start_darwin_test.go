package computerhost

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSystemStarterPassesTheReasonAndTheCode(t *testing.T) {
	program := filepath.Join(t.TempDir(), Program)
	script := "#!/bin/sh\necho starting >&2\necho 'fixture reason' >&2\nexit 4\n"
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	h := NewWith(program, t.TempDir(), System())
	t.Cleanup(func() { h.closeWithin(hostBounded(t)) })
	exit, err := h.Start("en")
	if err != nil {
		t.Fatal(err)
	}
	if left := hostAwait(t, exit); left != (Exit{Code: 4, Line: "fixture reason"}) {
		t.Fatalf("exit %+v", left)
	}
}
