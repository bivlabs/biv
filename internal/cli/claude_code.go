package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

var (
	claudeCodeMissing = setupLine{setupSaysNote, "Claude Code is not installed: %s", "Claude Code가 설치되어 있지 않아요: %s"}
	claudeCodeOld     = setupLine{setupSaysNote, "Claude Code %s can't run Biv's Claude models, which need %s or later\nUpdate: %s",
		"Claude Code %s로는 Biv가 쓰는 Claude 모델을 실행할 수 없어요. %s 이상이 필요해요\n업데이트: %s"}
)

var errTermsNotAccepted = errors.New("turning the Claude Code route on needs --accept-terms after reading the terms above")

func (c command) authClaudeCode(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	accept := false
	switch args[0] {
	case "status", "disable":
		if len(args) != 1 {
			return errUsage
		}
	case "enable":
		flags := flag.NewFlagSet("auth claude-code enable", flag.ContinueOnError)
		flags.BoolVar(&accept, "accept-terms", false, "accept the terms that enable shows and turn the route on")
		if err := parse(flags, args[1:], c.io.Err); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if flags.NArg() != 0 {
			return errUsage
		}
	default:
		return errUsage
	}
	source := c.client
	if c.management != nil {
		source = c.management
	}
	var status protocol.ClaudeCodeStatus
	var err error
	switch {
	case args[0] == "status":
		status, err = source.ClaudeCode(ctx)
	case args[0] == "disable":
		status, err = source.SetClaudeCode(ctx, protocol.ClaudeCodeChange{Enabled: false})
	case !accept:
		if status, err = source.ClaudeCode(ctx); err != nil {
			return err
		}
		fmt.Fprintln(c.io.Err, status.TermsNotice)
		if status.TermsURL != "" {
			fmt.Fprintln(c.io.Err, status.TermsURL)
		}
		return errTermsNotAccepted
	default:
		status, err = turnClaudeCodeOn(ctx, source)
		if claudeCodeNotFound(err) {
			if missing, readErr := source.ClaudeCode(ctx); readErr == nil && missing.InstallURL != "" {
				fmt.Fprintf(c.io.Err, claudeCodeMissing.en+"\n", missing.InstallURL)
			}
		}
	}
	if err != nil {
		return err
	}
	return c.print(status)
}

func turnClaudeCodeOn(ctx context.Context, engine *client.Client) (protocol.ClaudeCodeStatus, error) {
	change := protocol.ClaudeCodeChange{Enabled: true, AcceptTerms: true}
	status, err := engine.SetClaudeCode(ctx, change)
	if change.Executable = claudeCodeHere(); change.Executable != "" && claudeCodeNotFound(err) {
		return engine.SetClaudeCode(ctx, change)
	}
	return status, err
}

func claudeCodeNotFound(err error) bool {
	var refusal *client.HTTPError
	return errors.As(err, &refusal) && refusal.Code == "claude_code_not_installed"
}

func claudeCodeHere() string {
	path, err := exec.LookPath("claude")
	if err != nil || !filepath.IsAbs(path) {
		return ""
	}
	return path
}

func tellOldClaudeCode(ctx context.Context, talk *setupTalk, task, manage *client.Client) {
	slots, err := task.ModelSlots(ctx)
	if err != nil {
		return
	}
	needed := protocol.ClaudeCodeNeeded(slots)
	status, err := manage.ClaudeCode(ctx)
	if err != nil || !status.Installed || !status.Enabled || !protocol.ClaudeCodeOlder(status.Version, needed) {
		return
	}
	version, _, _ := strings.Cut(status.Version, " ")
	_ = talkTell(talk, claudeCodeOld, version, needed, claudeCodeUpdate(status.Executable))
}

func claudeCodeUpdate(path string) string {
	file, _ := filepath.EvalSymlinks(path)
	_, cask, _ := strings.Cut(file, "/Caskroom/")
	cask, _, _ = strings.Cut(cask, "/")
	switch {
	case cask == "claude-code":
		return "HOMEBREW_NO_AUTOREMOVE=1 brew uninstall claude-code && brew install claude-code@latest"
	case cask != "":
		return "brew upgrade " + cask
	case path == claudeCodeHere():
		return "claude update"
	}
	return quoteSetup(path) + " update"
}
