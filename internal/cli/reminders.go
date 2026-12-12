package cli

import (
	"context"
	"errors"
	"flag"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
)

func remindersCommand(ctx context.Context, c command, args []string, endpoint func(context.Context) (conn.Config, string, error)) error {
	flags := flag.NewFlagSet("reminders", flag.ContinueOnError)
	session := flags.String("session", "", "the conversation's ID")
	since := flags.String("since", "", "an RFC 3339 time; only what came due after it")
	if err := parse(flags, args, c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || protocol.ValidateID(*session) != nil {
		return errUsage
	}
	q := p.ThreadRemindersParams{Thread: p.ThreadID(*session)}
	if *since != "" {
		at, err := time.Parse(time.RFC3339Nano, *since)
		if err != nil {
			return errUsage
		}
		q.Since = &at
	}
	cfg, file, err := endpoint(ctx)
	if err != nil {
		return err
	}
	client, err := conn.Open(ctx, cfg, file, p.AttachParams{})
	if err != nil {
		return openFault(err, cfg.Socket)
	}
	defer client.Close()
	go func() {
		for range client.Events() {
		}
	}()
	result, err := client.ReadReminders(ctx, q)
	if err != nil {
		return err
	}
	return c.print(result)
}
