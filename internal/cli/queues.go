package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"path/filepath"
	"strings"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c command) queues(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	flags := flag.NewFlagSet("queue "+args[0], flag.ContinueOnError)
	if args[0] == "change" {
		raw := flags.String("json", "", "complete queue mutation JSON, including its idempotency ID and expected revision")
		stdin := flags.Bool("stdin", false, "read the mutation JSON from stdin")
		if err := parse(flags, args[1:], c.io.Err); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if flags.NArg() != 0 || (*raw == "") == !*stdin {
			return errUsage
		}
		var reader io.Reader = strings.NewReader(*raw)
		if *stdin {
			reader = c.io.In
		}
		data, err := io.ReadAll(io.LimitReader(reader, (4<<20)+1))
		if err != nil || len(data) > 4<<20 {
			return errors.Join(protocol.ErrInvalid, err)
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		var change protocol.QueueChange
		if err := decoder.Decode(&change); err != nil {
			return err
		}
		if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
			return protocol.ErrInvalid
		}
		if change.Request != nil {
			change.Request.Instructions = protocol.ApplicationInstructions(change.Request.Mode)
		}
		event, err := c.client.ChangeQueue(ctx, change)
		if err != nil {
			return err
		}
		return c.print(event)
	}
	var key protocol.QueueKey
	flags.StringVar(&key.Workspace, "workspace", ".", "queue workspace on the core machine")
	flags.StringVar(&key.SessionID, "session", "", "existing top-level conversation session")
	after := flags.Uint64("after", 0, "last consumed queue revision, for events")
	if args[0] != "get" && args[0] != "events" {
		return errUsage
	}
	if err := parse(flags, args[1:], c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || args[0] == "get" && *after != 0 {
		return errUsage
	}
	absolute, err := filepath.Abs(key.Workspace)
	if err != nil {
		return err
	}
	key.Workspace = absolute
	if args[0] == "get" {
		view, err := c.client.Queue(ctx, key)
		if err != nil {
			return err
		}
		return c.print(view)
	}
	_, err = c.client.QueueEvents(ctx, key, *after, func(event protocol.QueueEvent) error { return c.print(event) })
	return err
}
