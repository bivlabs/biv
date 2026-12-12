package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/bivlabs/biv/internal/protocol"
)

func queueQuery(key protocol.QueueKey) string {
	return url.Values{"workspace": {key.Workspace}, "session_id": {key.SessionID}}.Encode()
}

func (c *Client) Queue(ctx context.Context, key protocol.QueueKey) (protocol.QueueView, error) {
	if err := key.Validate(); err != nil {
		return protocol.QueueView{}, err
	}
	data, err := c.call(ctx, http.MethodGet, "/v1/queues?"+queueQuery(key), nil)
	if err != nil {
		return protocol.QueueView{}, err
	}
	var view protocol.QueueView
	if err := json.Unmarshal(data, &view); err != nil {
		return protocol.QueueView{}, err
	}
	if view.QueueKey != key {
		return protocol.QueueView{}, fmt.Errorf("%w: queue snapshot belongs to another scope", protocol.ErrProtocol)
	}
	return view, nil
}

func (c *Client) ChangeQueue(ctx context.Context, input protocol.QueueChange) (protocol.QueueEvent, error) {
	if err := input.Validate(); err != nil {
		return protocol.QueueEvent{}, err
	}
	body, err := json.Marshal(input)
	if err != nil {
		return protocol.QueueEvent{}, err
	}
	data, err := c.call(ctx, http.MethodPost, "/v1/queues", body)
	if err != nil {
		return protocol.QueueEvent{}, err
	}
	var event protocol.QueueEvent
	if err := json.Unmarshal(data, &event); err != nil {
		return protocol.QueueEvent{}, err
	}
	recorded, err := json.Marshal(event.Change)
	if err != nil || event.Kind != "change" || event.Key != input.QueueKey || event.Change == nil || !bytes.Equal(recorded, body) {
		return protocol.QueueEvent{}, fmt.Errorf("%w: queue receipt changed its submitted mutation", protocol.ErrProtocol)
	}
	return event, nil
}

func (c *Client) QueueEvents(ctx context.Context, key protocol.QueueKey, after uint64, consume func(protocol.QueueEvent) error) (cursor uint64, err error) {
	if err := key.Validate(); err != nil {
		return after, err
	}
	response, err := c.request(ctx, http.MethodGet, "/v1/queues/events?"+queueQuery(key)+"&after="+strconv.FormatUint(after, 10), nil)
	if err != nil {
		return after, err
	}
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	if err := checkResponse(response); err != nil {
		return after, err
	}
	cursor = after
	decoder := json.NewDecoder(response.Body)
	for {
		var event protocol.QueueEvent
		if err := decoder.Decode(&event); errors.Is(err, io.EOF) {
			return cursor, nil
		} else if err != nil {
			return cursor, err
		}
		if event.Key != key || event.Revision != cursor+1 {
			return cursor, fmt.Errorf("%w: queue event scope or cursor differs", protocol.ErrProtocol)
		}
		if err := consume(event); err != nil {
			return cursor, err
		}
		cursor = event.Revision
	}
}
