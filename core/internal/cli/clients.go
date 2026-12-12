package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"

	"github.com/bivlabs/biv/core/internal/control"
)

func (c command) clients(ctx context.Context, args []string) error {
	if len(args) != 2 {
		return errUsage
	}
	switch args[0] {
	case "register":
		if args[1] != "--request-stdin" {
			return errUsage
		}
		data, err := io.ReadAll(io.LimitReader(c.io.In, (16<<10)+1))
		if err != nil {
			return err
		}
		if len(data) > 16<<10 || !json.Valid(data) {
			return control.ErrInvalid
		}
		var issued control.Issued
		if err := c.client.Call(ctx, http.MethodPost, "/v1/client-sessions", json.RawMessage(data), &issued); err != nil {
			return err
		}
		return c.print(issued)
	case "revoke":
		if args[1] == "" {
			return errUsage
		}
		var receipt json.RawMessage
		if err := c.client.Call(ctx, http.MethodDelete, "/v1/client-sessions/"+url.PathEscape(args[1]), nil, &receipt); err != nil {
			return err
		}
		return c.print(receipt)
	default:
		return errors.Join(errUsage, control.ErrInvalid)
	}
}
