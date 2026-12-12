package claudecode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
)

type StatusRunner func(*exec.Cmd) ([]byte, error)

var ErrStatusLocked = errors.New("credential store locked")

func (c *Client) SubscriptionStatus(ctx context.Context, binding string, run StatusRunner) access.SignInState {
	executable := c.executable()
	if run == nil || ctx.Err() != nil || !filepath.IsAbs(executable) || !filepath.IsAbs(c.config.Directory) {
		return access.SignInTransient
	}
	cmd := exec.CommandContext(ctx, executable, "auth", "status")
	cmd.Env = []string{"CLAUDE_CONFIG_DIR=" + c.config.Directory, "HOME=" + c.config.Directory}
	cmd.Dir = c.config.Directory
	out, err := run(cmd)
	defer clear(out)
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return access.SignInTransient
	case errors.Is(err, ErrStatusLocked):
		return access.SignInLocked
	case err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1):
		return access.SignInTransient
	}
	var status struct {
		LoggedIn *bool           `json:"loggedIn"`
		Method   string          `json:"authMethod"`
		Email    string          `json:"email"`
		Org      string          `json:"orgId"`
		Error    json.RawMessage `json:"error"`
	}
	if json.Unmarshal(out, &status) != nil || status.LoggedIn == nil || len(status.Error) != 0 {
		return access.SignInTransient
	}
	if !*status.LoggedIn && status.Method == "none" {
		return access.SignInAbsent
	}
	if err != nil || !*status.LoggedIn || status.Method != provider.ClaudeAccountHost || status.Email == "" {
		return access.SignInTransient
	}
	digest := sha256.Sum256([]byte(status.Email + "\n" + status.Org))
	if hex.EncodeToString(digest[:16]) != binding {
		return access.SignInTransient
	}
	return access.SignInUsable
}
