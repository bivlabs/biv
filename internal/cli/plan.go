package cli

import (
	"context"
	"errors"
	"flag"
)

func planShow(args []string) bool {
	return len(args) > 1 && args[0] == "plan" && args[1] == "show"
}

func (c command) plan(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("plan show", flag.ContinueOnError)
	if err := parse(flags, args, c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 1 {
		return errUsage
	}
	receipt, err := c.client.Plan(ctx, flags.Arg(0))
	if err != nil {
		return err
	}
	return c.print(receipt)
}
