package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c command) graphs(ctx context.Context, args []string) error {
	if len(args) == 2 && args[0] == "list" {
		graphs, err := c.client.Graphs(ctx, args[1])
		if err != nil {
			return err
		}
		return c.print(graphs)
	}
	if len(args) == 3 && (args[0] == "status" || args[0] == "cancel") {
		var graph protocol.GraphView
		var err error
		if args[0] == "cancel" {
			graph, err = c.client.CancelGraph(ctx, args[1], args[2])
		} else {
			graph, err = c.client.Graph(ctx, args[1], args[2])
		}
		if err != nil {
			return err
		}
		return c.print(graph)
	}
	if len(args) == 0 || args[0] != "submit" {
		return errUsage
	}
	flags := flag.NewFlagSet("graph submit", flag.ContinueOnError)
	text := flags.String("json", "", "complete graph request with explicit request_id")
	stdin := flags.Bool("stdin", false, "read the complete graph request from stdin")
	if err := parse(flags, args[1:], c.io.Err); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 1 || (*stdin && *text != "") || (!*stdin && *text == "") {
		return errUsage
	}
	data := []byte(*text)
	if *stdin {
		var err error
		data, err = io.ReadAll(io.LimitReader(c.io.In, (8<<20)+1))
		if err != nil {
			return err
		}
	}
	if len(data) > 8<<20 {
		return protocol.ErrInvalid
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var request protocol.GraphRequest
	if err := decoder.Decode(&request); err != nil {
		return errors.Join(protocol.ErrInvalid, err)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return protocol.ErrInvalid
	}
	event, err := c.client.SubmitGraph(ctx, flags.Arg(0), request)
	if err != nil {
		return err
	}
	return c.print(event)
}
