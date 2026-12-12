package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"strconv"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c command) review(ctx context.Context, args []string, accept bool) error {
	name := "review"
	if accept {
		name = "accept"
	}
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	id := flags.String("request-id", rand.Text(), "idempotency ID; reuse with identical content after an uncertain response")
	var checks []uint64
	var review uint64
	if accept {
		flags.Uint64Var(&review, "review-sequence", 0, "exact recorded review to accept (required)")
	} else {
		flags.Func("check", "command_finished event sequence to classify as a check; repeatable, none selected by default", func(value string) error {
			n, err := strconv.ParseUint(value, 10, 64)
			if err == nil {
				checks = append(checks, n)
			}
			return err
		})
	}
	if err := parse(flags, args, c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 1 {
		return errUsage
	}
	runID := flags.Arg(0)
	var event protocol.Event
	var err error
	if accept {
		event, err = c.client.Accept(ctx, runID, protocol.AcceptanceRequest{RequestID: *id, ReviewSequence: review})
	} else {
		request := protocol.ReviewRequest{RequestID: *id, Checks: make([]protocol.CheckRef, 0, len(checks))}
		for _, sequence := range checks {
			request.Checks = append(request.Checks, protocol.CheckRef{RunID: runID, Sequence: sequence})
		}
		event, err = c.client.Review(ctx, runID, request)
	}
	if err != nil {
		return err
	}
	return c.print(event)
}
