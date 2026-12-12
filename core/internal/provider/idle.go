package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"time"
)

var ErrStreamIdle = errors.New("provider response sent no content within its limit")

type startLimitKey struct{}

func WithStartLimit(ctx context.Context, limit time.Duration) context.Context {
	return context.WithValue(ctx, startLimitKey{}, limit)
}

func StartLimit(ctx context.Context) (time.Duration, bool) {
	limit, ok := ctx.Value(startLimitKey{}).(time.Duration)
	return limit, ok
}

type idleTransport struct {
	base  *http.Transport
	idle  time.Duration
	stall time.Duration
}

func (t idleTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := t.base.RoundTrip(request)
	if err != nil || response.Body == nil || response.Body == http.NoBody {
		return response, err
	}
	first := t.idle
	if limit, ok := StartLimit(request.Context()); ok && limit < first {
		first = limit
	}
	response.Body = newIdleBody(response.Body, t.idle, t.stall, first)
	return response, nil
}

func (t idleTransport) CloseIdleConnections() {
	t.base.CloseIdleConnections()
}

type idleBody struct {
	body    io.ReadCloser
	idle    time.Duration
	stall   time.Duration
	timer   *time.Timer
	content *time.Timer
	quiet   atomic.Bool
	partial []byte
}

func newIdleBody(body io.ReadCloser, idle, stall, first time.Duration) *idleBody {
	b := &idleBody{body: body, idle: idle, stall: stall}
	quiet := func() {
		b.quiet.Store(true)
		_ = body.Close()
	}
	b.timer = time.AfterFunc(first, quiet)
	b.content = time.AfterFunc(stall, quiet)
	return b
}

func (b *idleBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	if b.quiet.Load() {
		return n, errors.Join(ErrStreamIdle, ErrIncompleteStream)
	}
	if n > 0 {
		b.timer.Reset(b.idle)
		if b.hasContent(p[:n]) {
			b.content.Reset(b.stall)
		}
	}
	return n, err
}

func (b *idleBody) Close() error {
	b.timer.Stop()
	b.content.Stop()
	return b.body.Close()
}

func (b *idleBody) hasContent(chunk []byte) bool {
	data, content := append(b.partial, chunk...), false
	for {
		end := bytes.IndexByte(data, '\n')
		if end < 0 {
			break
		}
		content = content || contentLine(data[:end])
		data = data[end+1:]
	}
	b.partial = append([]byte(nil), data...)
	if len(b.partial) > 64<<10 {
		b.partial, content = nil, true
	}
	return content
}

func contentLine(line []byte) bool {
	line = bytes.TrimSpace(line)
	switch {
	case len(line) == 0, line[0] == ':', bytes.HasPrefix(line, []byte("event:")),
		bytes.HasPrefix(line, []byte("id:")), bytes.HasPrefix(line, []byte("retry:")):
		return false
	case bytes.HasPrefix(line, []byte("data:")) && bytes.Contains(line, []byte("ping")):
		var event struct {
			Type string `json:"type"`
		}
		return json.Unmarshal(bytes.TrimSpace(line[len("data:"):]), &event) != nil || event.Type != "ping"
	}
	return true
}
