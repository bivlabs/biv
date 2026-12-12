package browser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

type HTMLRequest struct {
	HTML        string
	Width       int
	Height      int
	Interactive bool
	Loop        bool
	Workspace   string
	RunID       string
	RequestID   string
}

type TextRect struct {
	Text   string  `json:"text"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type Layout struct {
	Width              int        `json:"width"`
	Height             int        `json:"height"`
	DocumentWidth      int        `json:"document_width"`
	DocumentHeight     int        `json:"document_height"`
	HorizontalOverflow bool       `json:"horizontal_overflow"`
	TextRects          []TextRect `json:"text_rects"`
}

func (m *Manager) Observe(ctx context.Context, request HTMLRequest) (result Result, err error) {
	result.Mode = "local"
	defer func() {
		result.FetchedAt = time.Now().UTC()
		trimResult(&result)
		sum := sha256.Sum256([]byte(result.Text))
		result.SHA256 = hex.EncodeToString(sum[:])
		if err != nil {
			result.Complete = false
		}
	}()
	if len(request.HTML) > 1<<20 || !utf8.ValidString(request.HTML) ||
		request.Width < 1 || request.Width > 4096 || request.Height < 1 || request.Height > 4096 {
		return result, errors.New("local observation requires UTF-8 HTML up to 1 MiB and a viewport within 1..4096")
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	stop := context.AfterFunc(m.ctx, cancel)
	defer stop()
	m.closePage(request.Workspace, request.RunID)
	executable, err := m.executable(ctx, request.Loop)
	if err != nil {
		return result, err
	}
	release, err := m.pool.Acquire(ctx, admission.Owner{
		Workspace: request.Workspace, RunID: request.RunID, RequestID: request.RequestID,
		Interactive: request.Interactive,
	})
	if err != nil {
		return result, err
	}
	defer release()
	directory, err := os.MkdirTemp("", "biv-core-html-")
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(directory)) }()
	conn, err := startPipe(ctx, executable, []string{
		"--headless=new", "--remote-debugging-pipe", "--user-data-dir=" + directory,
		"--no-first-run", "--no-default-browser-check", "--disable-background-networking",
		"--disable-sync", "--disable-component-update", "--disable-extensions",
		"--disable-default-apps", "--disable-quic", "--no-proxy-server", mockKeychain,
		"--host-resolver-rules=MAP * ~NOTFOUND", "about:blank",
	})
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	return observeHTMLPage(ctx, conn, request)
}
