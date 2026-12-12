package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"

	"github.com/bivlabs/biv/core/internal/core"
)

type Client struct {
	http       *http.Client
	capability func() (string, error)
}

type HTTPError struct {
	Status             int
	Code               string
	Message            string
	AffectedActiveWork *int
}

func (e *HTTPError) Error() string { return e.Message }

func New(socket string) *Client {
	return &Client{http: &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socket)
			},
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func NewWithToken(socket, token string) *Client {
	return NewWithCapability(socket, func() (string, error) { return token, nil })
}

func NewWithCapability(socket string, capability func() (string, error)) *Client {
	c := New(socket)
	c.capability = capability
	return c
}

func (c *Client) Call(ctx context.Context, method, path string, body, result interface{}) (err error) {
	response, err := c.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	return decodeResponse(response, result)
}

func (c *Client) Send(ctx context.Context, method, path, contentType string, body io.Reader, result interface{}) error {
	response, err := c.send(ctx, method, path, contentType, body)
	if err != nil {
		return err
	}
	return decodeResponse(response, result)
}

func decodeResponse(response *http.Response, result interface{}) (err error) {
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	if err := checkResponse(response); err != nil {
		return err
	}
	if result != nil {
		if err := json.NewDecoder(response.Body).Decode(result); err != nil {
			return fmt.Errorf("decode core response: %w", err)
		}
	}
	return nil
}

func (c *Client) Events(ctx context.Context, id core.RunID, after uint64, consume func(core.Event) error) (err error) {
	response, err := c.request(ctx, http.MethodGet,
		"/v1/runs/"+string(id)+"/events?after="+strconv.FormatUint(after, 10), nil)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	if err := checkResponse(response); err != nil {
		return err
	}
	decoder := json.NewDecoder(response.Body)
	for {
		var event core.Event
		if err := decoder.Decode(&event); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return fmt.Errorf("read core event: %w", err)
		}
		if event.Sequence <= after || event.RunID != id {
			return fmt.Errorf("core returned an invalid event cursor")
		}
		after = event.Sequence
		if err := consume(event); err != nil {
			return err
		}
	}
}

func (c *Client) request(ctx context.Context, method, path string, payload interface{}) (*http.Response, error) {
	var data []byte
	if payload != nil {
		var err error
		data, err = json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("encode core request: %w", err)
		}
	}
	contentType := ""
	if payload != nil {
		contentType = "application/json"
	}
	return c.send(ctx, method, path, contentType, bytes.NewReader(data))
}

func (c *Client) send(ctx context.Context, method, path, contentType string, body io.Reader) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, "http://biv-core"+path, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	if c.capability != nil && path != "/v1/health" && path != "/v1/capabilities" {
		token, err := c.capability()
		if err != nil {
			return nil, err
		}
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("contact Biv Core (start it with 'biv-core start'): %w", err)
	}
	return response, nil
}

func checkResponse(response *http.Response) error {
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return nil
	}
	var failure struct {
		Error              string `json:"error"`
		Code               string `json:"code"`
		AffectedActiveWork *int   `json:"affected_active_work_count"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&failure); err != nil {
		return fmt.Errorf("core HTTP status %d", response.StatusCode)
	}
	return &HTTPError{Status: response.StatusCode, Code: failure.Code,
		Message: failure.Error, AffectedActiveWork: failure.AffectedActiveWork}
}
