package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

var claudeCodeMissing = setupLine{setupSaysNote, "Claude Code is not installed: %s", "Claude Code가 설치되어 있지 않아요: %s"}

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
		status, err = source.SetClaudeCode(ctx, protocol.ClaudeCodeChange{Enabled: true, AcceptTerms: true})
		var refusal *client.HTTPError
		if errors.As(err, &refusal) && refusal.Code == "claude_code_not_installed" {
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
