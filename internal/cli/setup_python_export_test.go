package cli

import (
	"io"
	"testing"
)

func PythonDownloadLine(lang string, states map[string]string) string {
	return pythonDownloadLine(lang, states)
}

func TestSetupPythonIsNotRunForSignInOnly(t *testing.T) {
	r := newSetupReceipt()
	if err := setupPython(setupEnv{ctx: t.Context(), signInOnly: true, talk: &setupTalk{out: io.Discard}, report: &r}); err != nil ||
		r.Components["python"] != (setupComponent{State: "unchecked"}) || r.Next != "" {
		t.Fatal(r, err)
	}
}
