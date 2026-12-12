package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/bivlabs/biv/core/internal/authflow"
)

func (c *Client) LoginEvents(ctx context.Context, id string, after uint64, consume func(authflow.Event) error) (err error) {
	response, err := c.request(ctx, http.MethodGet,
		"/v1/auth/logins/"+url.PathEscape(id)+"/events?after="+strconv.FormatUint(after, 10), nil)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	if err := checkResponse(response); err != nil {
		return err
	}
	decoder := json.NewDecoder(response.Body)
	for {
		var event authflow.Event
		if err := decoder.Decode(&event); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return fmt.Errorf("read login event: %w", err)
		}
		if event.Sequence <= after || event.Info.LoginID != id || event.Info.Sequence != event.Sequence {
			return fmt.Errorf("execution service returned an invalid login cursor")
		}
		after = event.Sequence
		if err := consume(event); err != nil {
			return err
		}
	}
}
