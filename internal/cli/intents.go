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

func (c command) intents(ctx context.Context, args []string) error {
	if len(args) == 2 && args[0] == "compare" {
		result, err := c.client.IntentComparison(ctx, args[1])
		if err != nil {
			return err
		}
		return c.print(result)
	}
	if len(args) == 0 || args[0] != "list" && args[0] != "get" && args[0] != "change" && args[0] != "inspect" {
		return errUsage
	}
	flags := flag.NewFlagSet("intent "+args[0], flag.ContinueOnError)
	if args[0] == "change" {
		raw := flags.String("json", "", "complete intent change with request ID and expected revision")
		stdin := flags.Bool("stdin", false, "read intent change JSON from stdin")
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
		data, err := io.ReadAll(io.LimitReader(reader, (128<<10)+1))
		if err != nil || len(data) > 128<<10 {
			return errors.Join(protocol.ErrInvalid, err)
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		var change protocol.IntentChange
		if err := decoder.Decode(&change); err != nil {
			return err
		}
		if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
			return protocol.ErrInvalid
		}
		record, err := c.client.ChangeIntent(ctx, change)
		if err != nil {
			return err
		}
		return c.print(record)
	}
	workspace := flags.String("workspace", ".", "workspace on the core machine")
	revision := flags.Uint64("revision", 0, "exact intent revision; zero reads latest")
	if err := parse(flags, args[1:], c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	absolute, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}
	if args[0] == "inspect" {
		if flags.NArg() != 0 || *revision != 0 {
			return errUsage
		}
		result, err := c.client.InspectWorkspace(ctx, absolute)
		if err != nil {
			return err
		}
		return c.print(result)
	}
	if args[0] == "list" {
		if flags.NArg() != 0 || *revision != 0 {
			return errUsage
		}
		records, err := c.client.Intents(ctx, absolute)
		if err != nil {
			return err
		}
		return c.print(records)
	}
	if flags.NArg() != 1 {
		return errUsage
	}
	record, err := c.client.Intent(ctx, absolute, flags.Arg(0), *revision)
	if err != nil {
		return err
	}
	return c.print(record)
}
