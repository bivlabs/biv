package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

func (c command) authLogin(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("auth login", flag.ContinueOnError)
	provider := flags.String("provider", "", "provider")
	requestID := flags.String("request-id", "", "unique login request ID")
	revision := flags.String("expected-revision", "", "observed oauth revision")
	loginID := flags.String("login-id", "", "reconnect to this login")
	after := flags.Uint64("after", 0, "last observed sequence")
	detach := flags.Bool("detach", false, "print current observation only")
	cancel := flags.Bool("cancel", false, "explicitly cancel this login")
	if err := parse(flags, args, io.Discard); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return errUsage
		}
		return err
	}
	if flags.NArg() != 0 || *cancel && *detach {
		return errUsage
	}
	seen := make(map[string]bool)
	flags.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	var expected uint64
	if seen["login-id"] {
		if protocol.ValidateAuthID(*loginID) != nil || seen["provider"] || seen["request-id"] || seen["expected-revision"] ||
			seen["after"] && (*cancel || *detach) {
			return errUsage
		}
	} else {
		var err error
		expected, err = strconv.ParseUint(*revision, 10, 64)
		if err != nil || protocol.ValidateAuthID(*requestID) != nil ||
			protocol.ValidateAuthRoute(*provider, "oauth") != nil || seen["cancel"] || seen["after"] {
			return errUsage
		}
	}
	if c.management == nil {
		return client.ErrManagement
	}
	var info protocol.LoginInfo
	var err error
	switch {
	case *cancel:
		if _, err := fmt.Fprintln(c.io.Err, "Cancelling only this login attempt; other work continues. Provider authorization is not revoked."); err != nil {
			return err
		}
		info, err = c.management.CancelLogin(ctx, *loginID)
	case *loginID != "":
		info, err = c.management.Login(ctx, *loginID)
	default:
		if err := c.authImpact(ctx, *provider, "oauth", expected); err != nil {
			var conflict *client.HTTPError
			if !errors.As(err, &conflict) || (conflict.Code != "revision_conflict" && conflict.Code != "auth_in_use") {
				return err
			}
		}
		info, err = c.management.StartLogin(ctx, protocol.LoginStart{
			Provider: *provider, RequestID: *requestID, ExpectedAuthRevision: expected,
		})
	}
	if err != nil {
		return err
	}
	if err := c.print(info); err != nil {
		return err
	}
	if *detach || *cancel || info.Terminal() {
		return nil
	}
	cursor := info.Sequence
	if seen["after"] {
		cursor = *after
	}
	return c.management.LoginEvents(ctx, info.LoginID, cursor, func(event protocol.LoginEvent) error {
		return c.print(event)
	})
}
