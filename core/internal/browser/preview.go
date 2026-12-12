package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

func SniffedType(data []byte) string { return http.DetectContentType(data) }

type Preview struct {
	ResultID, Version string
	StateLocator      string
	CheckOwner        func(context.Context) error
	URL, MediaType    string
	Data              []byte
	Page              string
}

func (m *Manager) Preview(ctx context.Context, workspace, run string, target Preview) error {
	request := OpenRequest{Workspace: workspace, RunID: run, Visible: true, Interactive: true, RequestID: "preview", preview: true}
	request.devPreview = target.URL != ""
	if target.Page != "" {
		if target.URL != "" || target.MediaType != "" {
			return errors.New("not a local preview page")
		}
		address, err := m.previews.open(workspace, target.Page)
		if err != nil {
			return err
		}
		target.URL = address
	}
	if target.URL != "" {
		if _, _, err := DevTarget(target.URL); err != nil || !strings.HasPrefix(target.URL, "http://") || target.MediaType != "" {
			return errors.New("not a local preview page")
		}
		request.URL, request.Dev = target.URL, true
		if target.Version != "" {
			if target.CheckOwner == nil || target.CheckOwner(ctx) != nil {
				return ErrPreviewServer
			}
			request.checked = &checkedDocument{url: target.URL, data: target.Data, locator: target.StateLocator}
			if err := request.checked.verifyStorage(workspaceProfile(filepath.Join(m.root, "biv"), workspace)); err != nil {
				return err
			}
			request.CheckDevOwner = target.CheckOwner
		}
	} else {
		switch target.MediaType {
		case "image/png", "image/jpeg", "image/gif", "image/webp", "application/pdf", "text/plain;charset=utf-8":
			request.document = "data:" + target.MediaType + ";base64," + base64.StdEncoding.EncodeToString(target.Data)
		default:
			return errors.New("not a preview document")
		}
	}
	_, err := m.open(ctx, m.ctx, request)
	if d := request.checked; d != nil {
		if why := d.failure.Load(); why != nil {
			return *why
		}
	}
	return err
}

var (
	ErrPreviewState    = errors.New("the checked workspace browser storage is unavailable")
	ErrPreviewChanged  = errors.New("checked preview content changed")
	ErrPreviewRedirect = errors.New("checked preview redirected")
	ErrPreviewServer   = errors.New("checked preview server unavailable")
)

func CheckPreviewResponse(ctx context.Context, address string, want []byte, owner func(context.Context) error) error {
	_, port, err := DevTarget(address)
	if err != nil || owner == nil || owner(ctx) != nil {
		return ErrPreviewServer
	}
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		}}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return ErrPreviewServer
	}
	resp, err := client.Do(req)
	if err != nil {
		return ErrPreviewServer
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 301, 302, 303, 307, 308:
		return ErrPreviewRedirect
	case http.StatusOK:
	default:
		return ErrPreviewServer
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(len(want))+1))
	if err != nil || owner(ctx) != nil {
		return ErrPreviewServer
	}
	if !bytes.Equal(body, want) {
		return ErrPreviewChanged
	}
	return nil
}

type checkedDocument struct {
	url     string
	locator string
	data    []byte
	failure atomic.Pointer[error]
}

func (d *checkedDocument) verifyStorage(dir string) error {
	if saved, err := stateLocator(dir, false); err != nil || saved != d.locator {
		return ErrPreviewState
	}
	return nil
}

func (d *checkedDocument) release(p *Page, session, id, address string, status int) error {
	params := map[string]any{"requestId": id}
	reason := ErrPreviewServer
	if address != d.url || (status >= 300 && status < 400) {
		reason = ErrPreviewRedirect
	}
	if status == http.StatusOK && address == d.url && ownedDevDocument(p.ctx, p, address) {
		reason = ErrPreviewChanged
		var body struct {
			Body          string
			Base64Encoded bool
		}
		if err := p.conn.call(p.ctx, session, "Fetch.getResponseBody", params, &body); err == nil {
			data := []byte(body.Body)
			if body.Base64Encoded {
				data, err = base64.StdEncoding.DecodeString(body.Body)
			}
			if err == nil && bytes.Equal(data, d.data) {
				return p.conn.call(p.ctx, session, "Fetch.continueRequest", params, nil)
			}
		}
	}
	d.failure.CompareAndSwap(nil, &reason)
	params["errorReason"] = "Aborted"
	return p.conn.call(p.ctx, session, "Fetch.failRequest", params, nil)
}
