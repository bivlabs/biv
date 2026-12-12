package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"io"
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
)

func (c command) steer(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("steer", flag.ContinueOnError)
	flags.SetOutput(c.io.Err)
	id := flags.String("request-id", rand.Text(), "idempotency ID for this instruction")
	text := flags.String("text", "", "additional instruction; permissions and limits are unchanged")
	stdin := flags.Bool("stdin", false, "read the instruction from stdin")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if len(flags.Args()) != 1 || *stdin && *text != "" {
		return errUsage
	}
	if *stdin {
		data, err := io.ReadAll(io.LimitReader(c.io.In, (64<<10)+1))
		if err != nil {
			return err
		}
		*text = string(data)
	}
	var receipt core.InstructionReceipt
	if err := c.client.Call(ctx, http.MethodPost, "/v1/runs/"+flags.Args()[0]+"/instructions",
		core.Instruction{RequestID: *id, Text: *text}, &receipt); err != nil {
		return err
	}
	return c.print(receipt)
}
