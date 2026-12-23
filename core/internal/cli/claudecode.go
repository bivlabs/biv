package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/bivlabs/biv/core/internal/client"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	"github.com/bivlabs/biv/core/internal/server"
)

func (c command) claudeCode(ctx context.Context, args []string) (err error) {
	if len(args) == 0 {
		return errUsage
	}
	var change *server.ClaudeCodeChange
	switch args[0] {
	case "status":
		if len(args) != 1 {
			return errUsage
		}
	case "enable":
		enabled := true
		change = &server.ClaudeCodeChange{Enabled: &enabled}
		for _, arg := range args[1:] {
			switch {
			case arg == "--accept-terms":
				change.AcceptTerms = true
			case strings.HasPrefix(arg, "-") || change.Executable != "":
				return errUsage
			default:
				change.Executable = arg
			}
		}
		if _, err := fmt.Fprintln(c.io.Err, claudecode.TermsNotice); err != nil {
			return err
		}
		if !change.AcceptTerms {
			return fmt.Errorf("%w: run again with --accept-terms to accept it", claudecode.ErrTermsNotAccepted)
		}
	case "disable":
		if len(args) != 1 {
			return errUsage
		}
		enabled := false
		change = &server.ClaudeCodeChange{Enabled: &enabled}
	default:
		return errUsage
	}
	report := struct {
		claudecode.Status
		Note string `json:"note"`
	}{}
	if c.client.Call(ctx, http.MethodGet, "/v1/health", nil, nil) == nil {
		operator := client.NewWithCapability(server.Socket(c.directory), func() (string, error) {
			return control.ReadOperatorToken(filepath.Join(c.directory, "control"))
		})
		var err error
		if change == nil {
			err = operator.Call(ctx, http.MethodGet, "/v1/auth/claude-code", nil, &report.Status)
		} else {
			err = operator.Call(ctx, http.MethodPost, "/v1/auth/claude-code", change, &report.Status)
			var refusal *client.HTTPError
			if change.Executable == "" && errors.As(err, &refusal) && refusal.Code == "claude_code_not_installed" {
				if here, lookErr := exec.LookPath("claude"); lookErr == nil && filepath.IsAbs(here) {
					change.Executable = here
					err = operator.Call(ctx, http.MethodPost, "/v1/auth/claude-code", change, &report.Status)
				}
			}
		}
		if err != nil {
			return err
		}
		report.Note = "The running runtime applies this to its next run; runs in progress keep their route."
		return c.print(report)
	}
	if err := os.MkdirAll(c.directory, 0700); err != nil {
		return err
	}
	release, err := server.LockInstance(c.directory)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, release()) }()
	path, err := resolveRuntimeStorage(ctx, c.directory)
	if err != nil {
		return err
	}
	db, err := openActiveDB(ctx, path)
	if err != nil {
		return storageBootError(err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	store, err := claudecode.OpenSQL(ctx, db)
	if err != nil {
		return err
	}
	directory := filepath.Join(c.directory, claudecode.ProfileDirectory)
	settings, err := store.Read(ctx)
	if err != nil {
		return err
	}
	if change != nil {
		if *change.Enabled {
			settings, err = claudecode.EnableSettings(settings, change.Executable, change.AcceptTerms)
		} else {
			settings.Enabled = false
		}
		if errors.Is(err, claudecode.ErrNotInstalled) {
			return fmt.Errorf("%w; install Claude Code (%s) or pass its path", err, claudecode.InstallURL)
		}
		if err == nil {
			err = store.Write(ctx, settings)
		}
		if err != nil {
			return err
		}
	}
	report.Status = claudecode.Inspect(ctx, directory, settings)
	report.Note = "No runtime is running; it reads this setting when it next starts."
	return c.print(report)
}
