package runtimes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	downloadHeaderWait = time.Minute
	downloadIdleWait   = time.Minute
)

var errDownloadStalled = errors.New("download stalled: no data arrived for too long")

var ErrWouldDownload = errors.New("would download")

type withoutDownloadKey struct{}

func WithoutDownload(ctx context.Context) context.Context {
	return context.WithValue(ctx, withoutDownloadKey{}, true)
}

func downloadClient(header, idle time.Duration) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = header
	return &http.Client{Transport: idleTransport{base: transport, idle: idle}}
}

type idleTransport struct {
	base http.RoundTripper
	idle time.Duration
}

func (t idleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(req.Context())
	resp, err := t.base.RoundTrip(req.WithContext(ctx))
	if err != nil {
		cancel(nil)
		return nil, err
	}
	body := &idleBody{body: resp.Body, ctx: ctx, cancel: cancel, idle: t.idle}
	body.timer = time.AfterFunc(t.idle, func() { cancel(errDownloadStalled) })
	resp.Body = body
	return resp, nil
}

type idleBody struct {
	body   io.ReadCloser
	ctx    context.Context
	cancel context.CancelCauseFunc
	idle   time.Duration
	timer  *time.Timer
	once   sync.Once
}

func (b *idleBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	if n > 0 {
		b.timer.Reset(b.idle)
	}
	if err != nil && errors.Is(context.Cause(b.ctx), errDownloadStalled) {
		return n, errDownloadStalled
	}
	return n, err
}

func (b *idleBody) Close() error {
	err := b.body.Close()
	b.once.Do(func() {
		b.timer.Stop()
		b.cancel(nil)
	})
	return err
}

const firstRunWait = 30 * time.Second

func firstRun(ctx context.Context, executable string, args []string) error {
	if len(args) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, firstRunWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = "/", []string{"PATH=/usr/bin:/bin"}, time.Second
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	said := strings.TrimSpace(string(out))
	if len(said) > 512 {
		said = said[len(said)-512:]
	}
	return fmt.Errorf("runtime %s did not run on this computer: %w: %s", filepath.Base(executable), errors.Join(err, ctx.Err()), said)
}
