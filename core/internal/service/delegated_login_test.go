package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestDelegatedLoginOwnsProcessAcrossScreenRequests(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "signin")
	const script = `#!/bin/sh
[ "$1" = auth ] && [ "$2" = login ] && [ -z "$ANTHROPIC_API_KEY" ] || exit 1
for key in code access_token id_token refresh_token token client_secret password error error_description; do
  printf 'https://example.invalid/callback?state=fixture&%s=fixture-private%%2F42\n' "$key" >&2
done
printf '%s\n' 'https://example.invalid/login?state=fixture#access_token=Zml4dHVyZQ==' 'https://example.invalid/login?state=fixture&originator=x&originator=y' >&2
printf '%s\n' 'See https://example.invalid/help' 'Open https://example.invalid/login/browser?state=fixture&code=true&originator=x' 'https://example.invalid/login/browser?state=fallback'
read -r line < "$CLAUDE_CONFIG_DIR/gate"
`
	if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "gate"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTHROPIC_API_KEY", "must-not-be-inherited")
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	var d delegatedLogins
	defer func() { stop(); d.wg.Wait() }()
	screen, detach := context.WithCancel(ctx)
	defer detach()
	route := claudecode.Status{Directory: dir, SignIn: claudecode.SignIn{Argv: []string{exe, "auth", "login"}}}
	start := func(screen context.Context, key string) (p.AuthLoginResult, error) {
		txn, err := d.admit(ctx, "owner", key, route)
		if err != nil {
			return p.AuthLoginResult{}, err
		}
		return d.wait(screen, txn)
	}
	handoff, err := start(screen, "attempt")
	if err != nil || handoff.Login == "" || handoff.URL != "https://example.invalid/login/browser?state=fixture&code=true&originator=x" {
		t.Fatal("delegated sign-in did not select the first valid request URL")
	}
	detach()
	if again, err := start(ctx, "attempt"); err != nil || again != handoff {
		t.Fatal("reconnect did not recover the active handoff")
	}
	if _, err := start(ctx, "different"); !errors.Is(err, core.ErrConflict) {
		t.Fatal("concurrent delegated sign-in not refused")
	}
	if ok, err := d.cancel(ctx, handoff.Login); !ok || err != nil {
		t.Fatal("could not cancel the delegated executable")
	}
	if active, _ := d.pending(); active {
		t.Fatal("cancel returned before the executable stopped")
	}
	if again, err := start(ctx, "attempt"); !errors.Is(err, context.Canceled) || again.URL != "" {
		t.Fatal("cancelled attempt retained or reopened its authorization URL")
	}
}
