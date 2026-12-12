package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"

	"github.com/bivlabs/biv/core/internal/processes"
)

func (c command) process(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	flags := flag.NewFlagSet("process "+args[0], flag.ContinueOnError)
	flags.SetOutput(c.io.Err)
	id := flags.String("request-id", rand.Text(), "idempotency identifier")
	run := flags.String("run-id", "", "active originating run with exec permission")
	timeout := flags.Int("timeout", 900, "process lifetime in seconds, independent of observers; 0 runs until it exits or is cancelled")
	after := flags.Uint64("after", 0, "last received process event sequence")
	text := flags.String("text", "", "literal stdin text")
	stdin := flags.Bool("stdin", false, "read process input bytes from stdin")
	eof := flags.Bool("eof", false, "close process stdin after queued bytes")
	pty := flags.Bool("pty", false, "allocate a macOS PTY instead of pipes; requires cols and rows")
	cols := flags.Int("cols", 0, "PTY columns, 1..500")
	rows := flags.Int("rows", 0, "PTY rows, 1..200")
	keep := flags.Bool("keep", false, "keep running after a one-shot, goal or child run ends normally")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	rest := flags.Args()
	switch args[0] {
	case "start":
		if *run == "" || len(rest) == 0 {
			return errUsage
		}
		var record processes.Record
		if err := c.client.Call(ctx, http.MethodPost, "/v1/runs/"+*run+"/processes",
			processes.Start{RequestID: *id, Argv: rest, Timeout: *timeout, PTY: *pty, Cols: *cols, Rows: *rows, Keep: *keep}, &record); err != nil {
			return err
		}
		return c.print(record)
	case "list":
		if len(rest) != 0 {
			return errUsage
		}
		var records []processes.Record
		if err := c.client.Call(ctx, http.MethodGet, "/v1/processes", nil, &records); err != nil {
			return err
		}
		return c.print(records)
	case "status", "attach", "write", "cancel", "resize":
		if len(rest) != 1 {
			return errUsage
		}
	default:
		return errUsage
	}
	path := "/v1/processes/" + rest[0]
	switch args[0] {
	case "resize":
		var receipt processes.Receipt
		if err := c.client.Call(ctx, http.MethodPost, path+"/resize",
			processes.Resize{RequestID: *id, Cols: *cols, Rows: *rows}, &receipt); err != nil {
			return err
		}
		return c.print(receipt)
	case "write":
		if *stdin && *text != "" {
			return errUsage
		}
		data := []byte(*text)
		if *stdin {
			var err error
			data, err = io.ReadAll(io.LimitReader(c.io.In, (64<<10)+1))
			if err != nil {
				return err
			}
		}
		var receipt processes.Receipt
		if err := c.client.Call(ctx, http.MethodPost, path+"/stdin",
			processes.Input{RequestID: *id, Data: data, EOF: *eof}, &receipt); err != nil {
			return err
		}
		return c.print(receipt)
	case "cancel":
		return c.client.Call(ctx, http.MethodPost, path+"/cancel", nil, nil)
	case "attach":
		return c.followProcess(ctx, rest[0], *after)
	case "status":
		var record processes.Record
		if err := c.client.Call(ctx, http.MethodGet, path, nil, &record); err != nil {
			return err
		}
		return c.print(record)
	default:
		return errUsage
	}
}

func (c command) followProcess(ctx context.Context, id string, after uint64) error {
	if err := c.client.ProcessEvents(ctx, id, after, func(event processes.Event) error { return c.print(event) }); err != nil {
		return err
	}
	var record processes.Record
	if err := c.client.Call(ctx, http.MethodGet, "/v1/processes/"+id, nil, &record); err != nil {
		return err
	}
	if record.State != processes.Completed {
		return fmt.Errorf("process %s is %s: %s", id, record.State, record.Error)
	}
	return nil
}
