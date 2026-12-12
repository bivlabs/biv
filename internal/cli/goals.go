package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c command) goals(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "create", "change":
		flags := flag.NewFlagSet("goal "+args[0], flag.ContinueOnError)
		raw := flags.String("json", "", "complete goal specification or explicit control JSON")
		stdin := flags.Bool("stdin", false, "read JSON from stdin")
		if err := parse(flags, args[1:], c.io.Err); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if (*raw == "") == !*stdin || args[0] == "create" && flags.NArg() != 0 ||
			args[0] == "change" && flags.NArg() != 1 {
			return errUsage
		}
		var reader io.Reader = strings.NewReader(*raw)
		if *stdin {
			reader = c.io.In
		}
		data, err := io.ReadAll(io.LimitReader(reader, (2<<20)+1))
		if err != nil || len(data) > 2<<20 {
			return errors.Join(protocol.ErrInvalid, err)
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if args[0] == "create" {
			var spec protocol.GoalSpec
			if err := decoder.Decode(&spec); err != nil {
				return err
			}
			if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
				return protocol.ErrInvalid
			}
			event, err := c.client.CreateGoal(ctx, spec)
			if err != nil {
				return err
			}
			return c.print(event)
		}
		var change protocol.GoalChange
		if err := decoder.Decode(&change); err != nil {
			return err
		}
		if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
			return protocol.ErrInvalid
		}
		event, err := c.client.ChangeGoal(ctx, flags.Arg(0), change)
		if err != nil {
			return err
		}
		return c.print(event)
	case "list":
		flags := flag.NewFlagSet("goal list", flag.ContinueOnError)
		workspace := flags.String("workspace", ".", "workspace on the core machine")
		if err := parse(flags, args[1:], c.io.Err); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if flags.NArg() != 0 {
			return errUsage
		}
		absolute, err := filepath.Abs(*workspace)
		if err != nil {
			return err
		}
		goals, err := c.client.Goals(ctx, absolute)
		if err != nil {
			return err
		}
		return c.print(goals)
	case "get":
		if len(args) != 2 {
			return errUsage
		}
		goal, err := c.client.Goal(ctx, args[1])
		if err != nil {
			return err
		}
		return c.print(goal)
	case "result":
		if len(args) != 2 {
			return errUsage
		}
		result, err := c.client.GoalResult(ctx, args[1])
		if err != nil {
			return err
		}
		if err := c.print(result); err != nil {
			return err
		}
		if result.Activity.Goal.State != "complete" {
			return fmt.Errorf("goal %s is %s: %s", args[1], result.Activity.Goal.State, result.Activity.Goal.Reason)
		}
		return nil
	case "events":
		flags := flag.NewFlagSet("goal events", flag.ContinueOnError)
		after := flags.Uint64("after", 0, "last consumed goal event sequence")
		if err := parse(flags, args[1:], c.io.Err); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if flags.NArg() != 1 {
			return errUsage
		}
		_, err := c.client.GoalEvents(ctx, flags.Arg(0), *after, func(event protocol.GoalEvent) error { return c.print(event) })
		return err
	default:
		return errUsage
	}
}
