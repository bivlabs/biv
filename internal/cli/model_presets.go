package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/internal/protocol"
)

const maxModelDocument = 64 << 10

const modelsUsage = `Usage: biv [connection flags] models COMMAND
  slots                 print the model slots
  slots set             replace the model slots with the JSON document on stdin
  default               print the pinned default model
  default set           pin the default model with the JSON document on stdin

Documents are the engine's own JSON: {"slots": [...]} for slots and the pinned
default's fields for default. They are piped on stdin, never typed in a flag.
The engine decides what is valid; a refusal exits 5, an engine without the
feature exits 4.`

func (c command) models(ctx context.Context, args []string) error {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		_, err := fmt.Fprintln(c.io.Out, modelsUsage)
		return err
	}
	if len(args) == 0 || args[0] != "slots" && args[0] != "default" {
		return errUsage
	}
	set := len(args) == 2 && args[1] == "set"
	if len(args) > 1 && !set {
		return errUsage
	}
	var document []byte
	if set {
		var err error
		if document, err = c.modelDocument(); err != nil {
			return err
		}
	}
	var (
		reply json.RawMessage
		err   error
	)
	switch {
	case args[0] == "slots" && set:
		reply, err = client.SetModelSlotsDocument(ctx, c.client, document)
	case args[0] == "slots":
		reply, err = client.ModelSlotsDocument(ctx, c.client)
	case set:
		reply, err = client.SetModelDefaultDocument(ctx, c.client, document)
	default:
		reply, err = client.ModelDefaultDocument(ctx, c.client)
	}
	if err != nil {
		return err
	}
	return c.print(reply)
}

func (c command) modelDocument() ([]byte, error) {
	if file, ok := c.io.In.(*os.File); ok {
		if info, err := file.Stat(); err != nil || info.Mode()&os.ModeCharDevice != 0 {
			return nil, fmt.Errorf("%w: the document must be piped on stdin", errUsage)
		}
	}
	data, err := io.ReadAll(io.LimitReader(c.io.In, maxModelDocument+1))
	if err != nil {
		return nil, fmt.Errorf("read the document on stdin: %w", err)
	}
	if len(data) > maxModelDocument || !json.Valid(data) {
		return nil, fmt.Errorf("%w: stdin is not one JSON document of at most %d bytes", protocol.ErrInvalid, maxModelDocument)
	}
	return data, nil
}
