package claudecode_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider/claudecode"
)

func TestClaudeStatusCarriesOnlyTheMaskedAccount(t *testing.T) {
	_, dir, _ := client(t, "text")
	status := claudecode.Inspect(t.Context(), dir, claudecode.Settings{Enabled: true, Executable: os.Args[0]})
	if !status.SignedIn || status.AccountLabel != "ow•••@example.test" {
		t.Fatalf("signed in %t, label %q", status.SignedIn, status.AccountLabel)
	}
	raw, err := json.Marshal(status)
	if err != nil || strings.Contains(string(raw), "owner@") || strings.Contains(string(raw), status.AccountLabel) {
		t.Fatalf("the status record shows the account: %s %v", raw, err)
	}
}
