package provider

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

type HTTPError struct {
	Status        int
	Code          string
	ProviderCode  string
	RequestID     string
	ModelNamed    bool
	Body          []byte
	RetryAfter    time.Duration
	HasRetryAfter bool
	ResetAt       time.Time
	Quota         *Quota
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("provider HTTP status %d", e.Status)
}

func (e *HTTPError) Is(target error) bool {
	return target == ErrAuthentication && (e.Status == 401 || e.Status == 403)
}

const (
	ResponseStartTimeout   = 5 * time.Minute
	StreamIdleTimeout      = 5 * time.Minute
	StreamKeepAliveTimeout = 15 * time.Minute
	StreamRetryStartLimit  = 30 * time.Second
)

func NewHTTPClient() *http.Client {
	return newHTTPClient(StreamIdleTimeout, StreamKeepAliveTimeout)
}

func newHTTPClient(idle, stall time.Duration) *http.Client {
	return &http.Client{
		Transport: idleTransport{base: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: ResponseStartTimeout,
			IdleConnTimeout:       90 * time.Second,
			MaxIdleConns:          16,
			MaxIdleConnsPerHost:   4,
			ForceAttemptHTTP2:     true,
		}, idle: idle, stall: stall},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func PKCE() (verifier, challenge, state string) {
	verifier = rand.Text() + rand.Text()
	digest := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(digest[:])
	state = rand.Text()
	return
}

func ReadSSE(ctx context.Context, body io.Reader, receive func(string, []byte) error) error {
	return ReadSSELimit(ctx, body, 4<<20, receive)
}

func ReadSSELimit(ctx context.Context, body io.Reader, limit int, receive func(string, []byte) error) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), limit)
	var event string
	var data []string
	size := 0
	dispatch := func() error {
		if len(data) == 0 {
			return nil
		}
		err := receive(event, []byte(strings.Join(data, "\n")))
		event, data, size = "", nil, 0
		return err
	}
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := scanner.Text()
		switch {
		case line == "":
			if err := dispatch(); err != nil {
				return err
			}
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimPrefix(strings.TrimPrefix(line, "event:"), " ")
		case strings.HasPrefix(line, "data:"):
			part := strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " ")
			size += len(part) + 1
			if size > limit {
				return fmt.Errorf("%w: provider stream record exceeds its byte limit", ErrOutputLimit)
			}
			data = append(data, part)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read provider stream: %w", err)
	}
	return errors.Join(ctx.Err(), dispatch())
}
