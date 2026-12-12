package claudecode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

var (
	_ provider.OwnLogin = (*Client)(nil)
	_ provider.RunEnder = (*Client)(nil)
)

const ProfileDirectory = "claude-code"
const ProfileFile = ProfileDirectory + "/" + settingsFile

const settingsFile = "biv-core-route.json"

type Settings struct {
	Enabled    bool   `json:"enabled"`
	Executable string `json:"executable,omitempty"`
}

func decodeSettings(data []byte, directory string) (Settings, error) {
	var settings Settings
	if json.Unmarshal(data, &settings) != nil || settings.Enabled && settings.Executable == "" {
		return Settings{}, fmt.Errorf("%w in %s", errUnreadableSetting, directory)
	}
	return settings, nil
}

func SignInCommand(executable, directory string) string {
	return "CLAUDE_CONFIG_DIR=" + shellQuote(directory) + " " + shellQuote(executable) + " auth login"
}

func (c *Client) SignInCommand() string {
	return SignInCommand(c.executable(), c.config.Directory)
}

func (s Status) SignInProcess(ctx context.Context) (*exec.Cmd, error) {
	argv := s.SignIn.Argv
	if len(argv) == 0 || !filepath.IsAbs(argv[0]) {
		return nil, ErrNotInstalled
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = environment(s.Directory, 0)
	return cmd, nil
}

func shellQuote(value string) string {
	const plain = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789@%+=:,./_-"
	if value != "" && strings.Trim(value, plain) == "" {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func SignedIn(ctx context.Context, executable, directory string) bool {
	_, _, err := login(ctx, executable, directory)
	return err == nil
}

func (c *Client) Login(ctx context.Context) (string, error) {
	c.mu.Lock()
	binding, fresh := c.binding, time.Since(c.bindingAt) < 30*time.Second
	c.mu.Unlock()
	if binding != "" && fresh {
		return binding, nil
	}
	binding, _, err := login(ctx, c.executable(), c.config.Directory)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	c.binding, c.bindingAt = binding, time.Now()
	c.mu.Unlock()
	return binding, nil
}

func login(ctx context.Context, executable, directory string) (string, string, error) {
	if _, err := exec.LookPath(executable); err != nil {
		return "", "", fmt.Errorf("%w: %w", provider.ErrCredentials, ErrNotInstalled)
	}
	cmd := exec.CommandContext(ctx, executable, "auth", "status")
	cmd.Env = environment(directory, 0)
	out, _ := cmd.Output()
	var status struct {
		LoggedIn bool   `json:"loggedIn"`
		Email    string `json:"email"`
		Org      string `json:"orgId"`
	}
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	if json.Unmarshal(out, &status) != nil || !status.LoggedIn {
		return "", "", fmt.Errorf("%w: %w", provider.ErrCredentials, ErrDelegatedLogin)
	}
	digest := sha256.Sum256([]byte(status.Email + "\n" + status.Org))
	return hex.EncodeToString(digest[:16]), provider.MaskAccount(status.Email), nil
}
