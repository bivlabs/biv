package browser

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type responseHeader struct{ Name, Value string }

func (p *Page) downloadResponse(session, id, frame, raw string, status int, headers []responseHeader) error {
	params := map[string]any{"requestId": id}
	var name string
	for _, h := range headers {
		if strings.EqualFold(h.Name, "Content-Disposition") {
			disposition, attrs, err := mime.ParseMediaType(h.Value)
			if err == nil && strings.EqualFold(disposition, "attachment") {
				name = filepath.Base(attrs["filename"])
				if name == "." || name == ".." || name == "/" || name == "" || strings.ContainsAny(name, "\\\x00\r\n") {
					name = "file"
				}
			}
		}
	}
	if name == "" || status < 200 || status >= 300 || p.downloadDir == "" || p.authorized == "" || p.authorized != siteOrigin(raw) || !p.mainRequest(session, frame) {
		return p.conn.call(p.ctx, session, "Fetch.continueRequest", params, nil)
	}
	ctx, cancel := context.WithTimeout(p.ctx, actionTimeout)
	defer cancel()
	var handle struct{ Stream string }
	if err := p.conn.call(ctx, session, "Fetch.takeResponseBodyAsStream", params, &handle); err != nil {
		return err
	}
	err := p.saveAttachment(ctx, session, handle.Stream, name)
	closeCtx, stop := context.WithTimeout(p.ctx, 5*time.Second)
	defer stop()
	return errors.Join(err, p.conn.call(closeCtx, session, "IO.close", map[string]string{"handle": handle.Stream}, nil),
		p.conn.call(closeCtx, session, "Fetch.failRequest", map[string]string{"requestId": id, "errorReason": "Aborted"}, nil))
}

func (p *Page) saveAttachment(ctx context.Context, session, handle, name string) (err error) {
	f, err := os.CreateTemp(p.downloadDir, "download-*-"+strings.ReplaceAll(name, "*", "_"))
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, f.Close())
		if err != nil {
			err = errors.Join(err, os.Remove(f.Name()))
		}
	}()
	const limit = 64 << 20
	var size int
	for {
		var chunk struct {
			Data               string
			Base64Encoded, EOF bool
		}
		if err := p.conn.call(ctx, session, "IO.read", map[string]any{"handle": handle, "size": 65536}, &chunk); err != nil {
			return err
		}
		data := []byte(chunk.Data)
		if chunk.Base64Encoded {
			var err error
			data, err = base64.StdEncoding.DecodeString(chunk.Data)
			if err != nil {
				return err
			}
		}
		size += len(data)
		if size > limit {
			return fmt.Errorf("the website download exceeds %d bytes", limit)
		}
		if _, err := f.Write(data); err != nil {
			return err
		}
		if chunk.EOF {
			return nil
		}
	}
}
