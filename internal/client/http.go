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
	"strings"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

type Client struct {
	http       *http.Client
	capability func(context.Context) (string, error)
	management bool
	prefixes   map[string][]protocol.Event
}

func New(socket string) *Client {
	return NewWithDialer(func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", socket)
	})
}

func NewWithToken(socket, token string) *Client {
	c := New(socket)
	c.capability = func(context.Context) (string, error) { return token, nil }
	return c
}

func NewWithDialer(dial func(context.Context, string, string) (net.Conn, error)) *Client {
	return &Client{http: &http.Client{
		Transport: &http.Transport{
			DialContext:           dial,
			DisableKeepAlives:     true,
			ResponseHeaderTimeout: 10 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

func NewWithCapability(dial func(context.Context, string, string) (net.Conn, error),
	capability func(context.Context) (string, error)) *Client {
	c := NewWithDialer(dial)
	c.capability = capability
	return c
}

type HTTPError struct {
	Status             int
	Message            string
	Code               string
	AffectedActiveWork *int
	PlanLimit          *protocol.PlanLimitWait
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("Biv Core HTTP %d: %s", e.Status, e.Message)
}

type ConnectionError struct{ Cause error }

func (e *ConnectionError) Error() string {
	return fmt.Sprintf("connect to execution service: %v", e.Cause)
}
func (e *ConnectionError) Unwrap() error { return e.Cause }

func (c *Client) request(ctx context.Context, method, path string, payload []byte) (*http.Response, error) {
	return c.requestAs(ctx, method, path, "application/json", payload)
}

func (c *Client) requestAs(ctx context.Context, method, path, contentType string, payload []byte) (*http.Response, error) {
	if c.management && !managementPath(method, path) {
		return nil, ErrManagement
	}
	private := c.management && method != http.MethodGet
	build := func(token string) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, method, "http://biv-core"+path, bytes.NewReader(payload))
		if err != nil {
			return nil, fmt.Errorf("create Biv Core request: %w", err)
		}
		if payload != nil {
			req.Header.Set("Content-Type", contentType)
		}
		if private {
			req.GetBody = nil
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return req, nil
	}
	token := ""
	if c.capability != nil {
		var err error
		if token, err = c.capability(ctx); err != nil {
			return nil, err
		}
	}
	if token == "" && c.management {
		return nil, ErrManagement
	}
	req, err := build(token)
	if err != nil {
		return nil, err
	}
	response, err := c.http.Do(req)
	if err != nil {
		return nil, &ConnectionError{Cause: err}
	}
	if response.StatusCode == http.StatusUnauthorized && token != "" && !private {
		if again, err := c.capability(ctx); err == nil && again != "" && again != token {
			_ = response.Body.Close()
			if req, err = build(again); err != nil {
				return nil, err
			}
			if response, err = c.http.Do(req); err != nil {
				return nil, &ConnectionError{Cause: err}
			}
		}
	}
	return response, nil
}

func managementPath(method, path string) bool {
	switch {
	case path == "/v1/capabilities", path == "/v1/auth", strings.HasPrefix(path, "/v1/auth/"), path == "/v1/skills/packs":
		return true
	case method == http.MethodPost && (path == "/v1/skills/reload" || path == "/v1/skills/folders"):
		return true
	}
	return false
}

func checkResponse(response *http.Response) error {
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return nil
	}
	failure := struct {
		Error              string                  `json:"error"`
		Code               string                  `json:"code"`
		AffectedActiveWork *int                    `json:"affected_active_work_count"`
		PlanLimit          *protocol.PlanLimitWait `json:"plan_limit"`
	}{}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&failure); err != nil || failure.Error == "" {
		failure.Error = http.StatusText(response.StatusCode)
	}
	return &HTTPError{Status: response.StatusCode, Message: failure.Error,
		Code: failure.Code, AffectedActiveWork: failure.AffectedActiveWork, PlanLimit: failure.PlanLimit}
}

func (c *Client) call(ctx context.Context, method, path string, body []byte) (result json.RawMessage, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	response, err := c.request(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	if err := checkResponse(response); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(response.Body)
	if err := decoder.Decode(&result); err != nil {
		return nil, fmt.Errorf("%w: JSON response: %w", protocol.ErrProtocol, err)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: trailing response data", protocol.ErrProtocol)
	}
	return result, nil
}
