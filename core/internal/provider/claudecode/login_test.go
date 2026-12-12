package claudecode_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
)

func TestAMissingClaudeCodeIsToldApartFromASignedOutOne(t *testing.T) {
	c, dir, _ := client(t, "signed-out")
	if _, err := c.Login(t.Context()); !errors.Is(err, provider.ErrCredentials) || errors.Is(err, provider.ErrClaudeCodeNotInstalled) {
		t.Fatalf("a signed-out Claude Code was reported as %v", err)
	}
	missing, err := claudecode.New(claudecode.Config{Executable: filepath.Join(dir, "missing-claude"), Directory: dir, Bridge: []string{os.Args[0]}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := missing.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := missing.Login(t.Context()); !errors.Is(err, provider.ErrCredentials) || !errors.Is(err, provider.ErrClaudeCodeNotInstalled) {
		t.Fatalf("a missing Claude Code was reported as %v", err)
	}
}
