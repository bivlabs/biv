package cli

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func (c command) auth(ctx context.Context, args []string) error {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		_, err := fmt.Fprintln(c.io.Out, `Usage: biv [connection flags] auth COMMAND
  status
  change --request-id ID
  set-key --provider NAME --request-id ID --expected-revision N --stdin
  logout --provider NAME --mode api-key|oauth --request-id ID --expected-revision N
  login --provider NAME --request-id ID --expected-revision N [--detach]
  login --login-id ID [--after N] [--detach|--cancel]
  claude-code status|enable --accept-terms|disable

Management requires explicit private delivery in runtime.json or
--core-socket PATH --management-capability-file PATH.
Key input must be piped on stdin; values are never accepted in flags or environment.
Changes affect the selected shared instance. Active work blocks changes.
After an uncertain key/logout response, use auth change with the same request ID.
Login URLs are displayed for manual use on the runtime host; no browser is launched.
Interrupting observation only detaches; --cancel explicitly cancels the login.
Logout removes the local record; provider sessions are not revoked.`)
		return err
	}
	if len(args) == 0 {
		return errUsage
	}
	if args[0] == "status" {
		if len(args) != 1 {
			return errUsage
		}
		source := c.client
		if c.management != nil {
			source = c.management
		}
		entries, err := source.AuthStatus(ctx)
		if err != nil {
			return err
		}
		return c.print(entries)
	}
	if args[0] == "login" {
		return c.authLogin(ctx, args[1:])
	}
	if args[0] == "claude-code" {
		return c.authClaudeCode(ctx, args[1:])
	}
	if args[0] != "set-key" && args[0] != "logout" && args[0] != "change" {
		return errUsage
	}
	flags := flag.NewFlagSet("auth "+args[0], flag.ContinueOnError)
	requestID := flags.String("request-id", "", "unique change ID")
	var provider, mode, revision string
	var stdin bool
	if args[0] != "change" {
		flags.StringVar(&provider, "provider", "", "provider")
		flags.StringVar(&revision, "expected-revision", "", "observed auth revision")
	}
	if args[0] == "set-key" {
		flags.BoolVar(&stdin, "stdin", false, "private piped input")
		mode = "api-key"
	}
	if args[0] == "logout" {
		flags.StringVar(&mode, "mode", "", "selected auth mode")
	}
	if err := parse(flags, args[1:], io.Discard); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return errUsage
		}
		return err
	}
	if flags.NArg() != 0 || protocol.ValidateAuthID(*requestID) != nil {
		return errUsage
	}
	var expected uint64
	if args[0] != "change" {
		var err error
		expected, err = strconv.ParseUint(revision, 10, 64)
		if err != nil || protocol.ValidateAuthRoute(provider, mode) != nil || args[0] == "set-key" && !stdin {
			return errUsage
		}
	}
	if c.management == nil {
		return client.ErrManagement
	}
	if args[0] == "change" {
		receipt, err := c.management.AuthChange(ctx, *requestID)
		if err != nil {
			return err
		}
		return c.print(receipt)
	}
	if err := c.authImpact(ctx, provider, mode, expected); err != nil {
		return err
	}
	input := protocol.AuthDelete{RequestID: *requestID, ExpectedAuthRevision: expected}
	if args[0] == "logout" {
		receipt, err := c.management.DeleteAuth(ctx, provider, mode, input)
		if err != nil {
			return fmt.Errorf("auth change %s; inspect auth change --request-id %s before any retry: %w", *requestID, *requestID, err)
		}
		return c.print(receipt)
	}
	if file, ok := c.io.In.(*os.File); ok {
		info, err := file.Stat()
		if err != nil || info.Mode()&os.ModeCharDevice != 0 {
			return fmt.Errorf("%w: API key input requires a pipe or private file on stdin", protocol.ErrAuthInput)
		}
	}
	key := make([]byte, (16<<10)+3)
	defer clear(key)
	n, err := io.ReadFull(c.io.In, key)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("%w: private stdin read", protocol.ErrAuthInput)
	}
	value := bytes.TrimSuffix(bytes.TrimSuffix(key[:n], []byte("\n")), []byte("\r"))
	receipt, err := c.management.SaveAPIKey(ctx, provider, *requestID, expected, value)
	if err != nil {
		return fmt.Errorf("auth change %s; inspect auth change --request-id %s without resending the key: %w", *requestID, *requestID, err)
	}
	return c.print(receipt)
}

func (c command) authImpact(ctx context.Context, provider, mode string, revision uint64) error {
	entries, err := c.management.AuthStatus(ctx)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Provider != provider || entry.Mode != mode {
			continue
		}
		impact := "unknown"
		if entry.AffectedActiveWork != nil {
			impact = strconv.Itoa(*entry.AffectedActiveWork)
		}
		if _, err := fmt.Fprintf(c.io.Err,
			"Selected shared instance: %s/%s revision %d; affected active work: %s. Changes affect future work; no work will be stopped. Local logout does not revoke provider sessions.\n",
			provider, mode, entry.Revision, impact); err != nil {
			return err
		}
		if entry.Revision != revision {
			return &client.HTTPError{Status: http.StatusConflict, Code: "revision_conflict", Message: "auth revision changed; inspect status"}
		}
		if entry.AffectedActiveWork == nil {
			return fmt.Errorf("%w: management impact unavailable", protocol.ErrProtocol)
		}
		if *entry.AffectedActiveWork > 0 {
			return &client.HTTPError{Status: http.StatusConflict, Code: "auth_in_use", Message: "active work retains this auth binding", AffectedActiveWork: entry.AffectedActiveWork}
		}
		return nil
	}
	return fmt.Errorf("%w: selected auth route absent", protocol.ErrProtocol)
}
