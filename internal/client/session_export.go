package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c *Client) ExportSession(ctx context.Context, id, format string, consume func(io.Reader) error) (err error) {
	if err := protocol.ValidateID(id); err != nil {
		return err
	}
	if format != "markdown" && format != "jsonl" {
		return fmt.Errorf("%w: export format %q", protocol.ErrInvalid, format)
	}
	response, err := c.request(ctx, http.MethodGet, "/v1/sessions/"+id+"/export?"+url.Values{"format": {format}}.Encode(), nil)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	if err := checkResponse(response); err != nil {
		return err
	}
	return consume(response.Body)
}
