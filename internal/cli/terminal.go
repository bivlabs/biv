package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"

	"github.com/bivlabs/biv/internal/protocol"
	"github.com/bivlabs/biv/internal/terminal"
)

func (c command) terminal(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("terminal", flag.ContinueOnError)
	if err := parse(flags, args, c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 1 {
		return errUsage
	}
	id := flags.Arg(0)
	if err := protocol.ValidateID(id); err != nil {
		return err
	}
	bridge := terminal.New(ctx, c.client, id)
	bridge.SetStdin(c.io.In)
	bridge.SetStdout(c.io.Out)
	bridge.SetStderr(c.io.Err)
	err := bridge.Run()
	var reportErr error
	if bridge.PendingInput != nil {
		_, reportErr = fmt.Fprintf(c.io.Err, "Unresolved input request %s (%d bytes); do not resend it with a new ID.\n",
			bridge.PendingInput.RequestID, len(bridge.PendingInput.Data))
	}
	if bridge.PendingResize != nil {
		_, writeErr := fmt.Fprintf(c.io.Err, "Unresolved resize request %s; do not retry it with a new ID.\n", bridge.PendingResize.RequestID)
		reportErr = errors.Join(reportErr, writeErr)
	}
	if err == terminal.ErrDetached {
		_, writeErr := fmt.Fprintf(c.io.Err, "\nDetached from process %s; no cancellation was requested.\n", id)
		return errors.Join(reportErr, writeErr)
	}
	return errors.Join(err, reportErr)
}
