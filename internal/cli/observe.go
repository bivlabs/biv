package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/bivlabs/biv/internal/protocol"
)

type RunError struct {
	ID    string
	State protocol.State
	Cause string
}

func (e *RunError) Error() string {
	return fmt.Sprintf("run %s is %s: %s", e.ID, e.State, e.Cause)
}

func (c command) status(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("status", flag.ContinueOnError)
	if err := parse(flags, args, c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	switch flags.NArg() {
	case 0:
		runs, err := c.client.List(ctx)
		if err != nil {
			return err
		}
		return c.print(runs)
	case 1:
		run, err := c.client.Snapshot(ctx, flags.Arg(0))
		if err != nil {
			return err
		}
		return c.print(run)
	default:
		return errUsage
	}
}

func (c command) cancel(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("cancel", flag.ContinueOnError)
	if err := parse(flags, args, c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 1 {
		return errUsage
	}
	return c.client.Cancel(ctx, flags.Arg(0))
}

func (c command) attach(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("attach", flag.ContinueOnError)
	after := flags.Uint64("after", 0, "last successfully received event sequence")
	observe := addObserveFlags(flags)
	id, err := parseRun(flags, args, c)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if err := observe.resolve(); err != nil {
		return err
	}
	if observe.output == "text" && observe.questions == "wait" {
		return c.follow(ctx, id, *after)
	}
	return c.observe(ctx, id, *after, observe)
}

func (c command) follow(ctx context.Context, id string, after uint64) error {
	cursor, err := c.client.Events(ctx, id, after, func(event protocol.Event) error {
		if err := c.print(event); err != nil {
			return err
		}
		c.auditLine(event)
		return nil
	})
	if err != nil {
		return fmt.Errorf("follow run %s after sequence %d: %w", id, cursor, err)
	}
	run, err := c.client.Snapshot(ctx, id)
	if err != nil {
		return fmt.Errorf("confirm run %s after sequence %d: %w", id, cursor, err)
	}
	if run.State != protocol.Completed {
		return &RunError{ID: id, State: run.State, Cause: run.Error}
	}
	if run.Sequence != cursor {
		return fmt.Errorf("%w: run %s ended at sequence %d; received through %d",
			protocol.ErrProtocol, id, run.Sequence, cursor)
	}
	return nil
}

func (c command) auditLine(event protocol.Event) {
	if event.Kind != "completion_audit" {
		return
	}
	audit, err := protocol.DecodeCompletionAudit(event)
	if err != nil {
		fmt.Fprintf(c.io.Err, "audit: the record could not be read: %v\n", err)
		return
	}
	if counts := protocol.AuditCounts(audit.Findings); len(counts) > 0 {
		fmt.Fprintf(c.io.Err, "audit · %s\n", strings.Join(counts, " · "))
	}
}
