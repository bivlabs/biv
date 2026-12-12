package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/bivlabs/biv/core/internal/processes"
)

func (c *Client) ProcessEvents(ctx context.Context, id string, after uint64, consume func(processes.Event) error) (err error) {
	response, err := c.request(ctx, http.MethodGet,
		"/v1/processes/"+id+"/events?after="+strconv.FormatUint(after, 10), nil)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	if err := checkResponse(response); err != nil {
		return err
	}
	decoder := json.NewDecoder(response.Body)
	for {
		var event processes.Event
		if err := decoder.Decode(&event); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return fmt.Errorf("read process event: %w", err)
		}
		if event.Sequence <= after || event.ProcessID != id {
			return fmt.Errorf("core returned an invalid process event cursor")
		}
		after = event.Sequence
		if err := consume(event); err != nil {
			return err
		}
	}
}
