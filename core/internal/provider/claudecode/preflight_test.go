package claudecode

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/access"
)

func TestSubscriptionStatusUsesOnlyIsolatedStatusForThePin(t *testing.T) {
	dir := t.TempDir()
	c := &Client{config: Config{Directory: dir, Executable: filepath.Join(dir, "fixture")}}
	sum := sha256.Sum256([]byte("account\norg"))
	pin := hex.EncodeToString(sum[:16])
	t.Setenv("ANTHROPIC_API_KEY", "unrelated")
	for _, tc := range []struct {
		name, out string
		err       error
		want      access.SignInState
	}{
		{"match", `{"loggedIn":true,"authMethod":"claude.ai","email":"account","orgId":"org"}`, nil, access.SignInUsable},
		{"replacement", `{"loggedIn":true,"authMethod":"claude.ai","email":"other","orgId":"org"}`, nil, access.SignInTransient},
		{"paid", `{"loggedIn":true,"authMethod":"api_key","email":"account","orgId":"org"}`, nil, access.SignInTransient},
		{"absent", `{"loggedIn":false,"authMethod":"none"}`, nil, access.SignInAbsent},
		{"locked", "", ErrStatusLocked, access.SignInLocked},
		{"failed", `{"loggedIn":false,"authMethod":"none"}`, errors.New("private diagnostic"), access.SignInTransient},
		{"ambiguous", `{}`, nil, access.SignInTransient},
		{"malformed", `{`, nil, access.SignInTransient},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			got := c.SubscriptionStatus(t.Context(), pin, func(cmd *exec.Cmd) ([]byte, error) {
				calls++
				if !slices.Equal(cmd.Args, []string{c.config.Executable, "auth", "status"}) || cmd.Dir != dir ||
					cmd.Stdin != nil || !slices.Contains(cmd.Env, "CLAUDE_CONFIG_DIR="+dir) ||
					slices.ContainsFunc(cmd.Env, func(s string) bool { return strings.HasPrefix(s, "ANTHROPIC_API_KEY=") }) {
					t.Fatal("unexpected status invocation")
				}
				return []byte(tc.out), tc.err
			})
			if got != tc.want || calls != 1 {
				t.Fatalf("got=%s want=%s status calls=%d", got, tc.want, calls)
			}
		})
	}
	if got := c.SubscriptionStatus(t.Context(), pin, nil); got != access.SignInTransient {
		t.Fatalf("no runner: %s", got)
	}
}
