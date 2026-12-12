package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/processes"
	p "github.com/bivlabs/biv/core/protocol"
)

var ErrPreviewRefused = errors.New("This result cannot be opened in Biv.")

type PreviewResolver interface {
	Executable(context.Context) (string, error)
	OwnsPort(context.Context, string, string, int) bool
}

type localPreviewResolver struct{ engine *core.Engine }

func (r localPreviewResolver) Executable(ctx context.Context) (string, error) {
	return browser.PreviewExecutable(ctx, r.engine.Browser)
}

func (r localPreviewResolver) OwnsPort(ctx context.Context, workspace, process string, port int) bool {
	for _, rec := range r.engine.Processes.List() {
		if rec.ID == process && rec.State == processes.Running && rec.Owner.Workspace == workspace {
			_, err := processes.PortHolder(ctx, port, []processes.Record{rec})
			return err == nil
		}
	}
	return false
}

func (s *Threads) PreviewKind(ctx context.Context, run core.Run) func(p.Item, core.Event) string {
	if s.PreviewWindow == nil || run.Request.Loop.Version != 1 || previewHeadless(run) {
		return nil
	}
	return func(item p.Item, receipt core.Event) string {
		kind, _ := s.resolvePreview(ctx, run, item, receipt)
		return kind
	}
}

func (s *Threads) resolvePreview(ctx context.Context, run core.Run, item p.Item, receipt core.Event) (string, browser.Preview) {
	if item.Kind == p.ItemEvidence {
		_, kind := verifiedCheck(receipt)
		return kind, browser.Preview{}
	}
	kind, target := s.recordedTarget(ctx, run, item, receipt)
	if kind != "" {
		if _, err := s.PreviewResolver.Executable(ctx); err != nil {
			return "", browser.Preview{}
		}
	}
	return kind, target
}

func (s *Threads) recordedTarget(ctx context.Context, run core.Run, item p.Item, receipt core.Event) (string, browser.Preview) {
	var target browser.Preview
	if ctx.Err() != nil || item.Detail == nil || run.Request.Loop.Version != 1 {
		return "", target
	}
	ws, d := run.Request.Workspace, item.Detail
	switch d.Tool {
	case "browser_screenshot":
		a := receipt.BrowserAction
		if a != nil && a.Action == "screenshot" && a.Error == "" && a.Screenshot != nil {
			id := a.Screenshot.Image.ID
			if ok, err := s.Engine.Images.Owns(ctx, ws, id); err == nil && ok {
				if ref, data, err := s.Engine.Images.Get(ctx, id); err == nil {
					return "image", browser.Preview{MediaType: ref.MediaType, Data: data}
				}
			}
		}
	case "browser_open":
		a := receipt.BrowserAction
		if a != nil && a.Action == "open" && a.Error == "" && a.Page != nil && a.Page.Mode == "dev" && a.Server != nil {
			return s.devPreview(ctx, run, a.Page.URL, a.Server.ProcessID)
		}
	case "process_read":
		var v processes.View
		if json.Unmarshal([]byte(d.Output), &v) == nil && v.Process.Owner.RunID == string(run.ID) {
			for _, event := range v.Events {
				if event.Stream != "stdout" || event.ProcessID != v.Process.ID {
					continue
				}
				for word := range strings.FieldsSeq(string(event.Data)) {
					if strings.HasPrefix(word, "http://") {
						return s.devPreview(ctx, run, word, v.Process.ID)
					}
				}
			}
		}
	case "read_file", "write_file", "edit_file", "append_file", "image_generation":
		var name string
		if f := receipt.File; f != nil && f.Outcome == "applied" {
			name = f.Path
		} else if d.Tool == "read_file" && len(d.Paths) == 1 {
			name = d.Paths[0]
		}
		if name != "" {
			return s.filePreview(ws, name)
		}
	}
	return "", target
}

func (s *Threads) devPreview(ctx context.Context, run core.Run, address, process string) (string, browser.Preview) {
	_, port, err := browser.DevTarget(address)
	if err == nil && strings.HasPrefix(address, "http://") && process != "" {
		if s.PreviewResolver.OwnsPort(ctx, run.Request.Workspace, process, port) {
			return "page", browser.Preview{URL: address}
		}
	}
	return "", browser.Preview{}
}

func (s *Threads) filePreview(ws, name string) (string, browser.Preview) {
	if kind, _ := previewType(name); kind == "" {
		return "", browser.Preview{}
	}
	data, err := core.PreviewFile(s.Engine, ws, name, images.MaxBytes)
	if err != nil {
		return "", browser.Preview{}
	}
	return filePreviewBytes(ws, name, data)
}

func filePreviewBytes(ws, name string, data []byte) (string, browser.Preview) {
	kind, mime := previewType(name)
	if kind == "" {
		return "", browser.Preview{}
	}
	if kind == "text" && (!utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 || bytes.HasPrefix(data, []byte("#!"))) ||
		kind != "text" && browser.SniffedType(data) != mime {
		return "", browser.Preview{}
	}
	if kind == "page" {
		if !filepath.IsAbs(name) {
			name = filepath.Join(ws, name)
		}
		return kind, browser.Preview{Page: name}
	}
	return kind, browser.Preview{MediaType: mime, Data: data}
}

func previewType(name string) (string, string) {
	kind, mime := "", ""
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		kind, mime = "image", "image/png"
	case ".jpg", ".jpeg":
		kind, mime = "image", "image/jpeg"
	case ".gif":
		kind, mime = "image", "image/gif"
	case ".webp":
		kind, mime = "image", "image/webp"
	case ".pdf":
		kind, mime = "pdf", "application/pdf"
	case ".txt", ".md", ".log", ".csv", ".json":
		kind, mime = "text", "text/plain;charset=utf-8"
	case ".html", ".htm":
		kind, mime = "page", "text/html; charset=utf-8"
	}
	return kind, mime
}

func (s *Threads) OpenPreview(ctx context.Context, who control.Principal, q p.PreviewOpenParams) (p.Empty, error) {
	if err := require(who, "read"); err != nil {
		return p.Empty{}, err
	}
	if connectionFor(ctx, who) != nil && !who.HasGrant("control") {
		return p.Empty{}, control.ErrForbidden
	}
	id, suffix, ok := strings.Cut(string(q.Item), ":")
	if !ok || id == "" || s.PreviewWindow == nil {
		return p.Empty{}, ErrPreviewRefused
	}
	run, _, err := s.Engine.Status(core.RunID(id))
	if err != nil || run.Request.Loop.Version != 1 || !s.Checks.Run(who, run) || run.ParentRunID != "" {
		return p.Empty{}, ErrPreviewRefused
	}
	headless := previewHeadless(run)
	if !headless && run.Attendance == p.Attended && !trustedPreview(ctx, who, run, false) {
		return p.Empty{}, control.ErrForbidden
	}
	if seq, err := strconv.ParseUint(suffix, 10, 64); err == nil && seq != 0 && seq <= run.Sequence && strconv.FormatUint(seq, 10) == suffix {
		_, batch, _, err := s.Engine.EventBatch(run.ID, seq-1)
		if err != nil {
			return p.Empty{}, err
		}
		if len(batch) > 0 && batch[0].Kind == "completion_verdict" && batch[0].CompletionVerdict != nil && len(batch[0].CompletionVerdict.Checks) > 0 {
			if headless {
				check, kind := verifiedCheck(batch[0])
				if kind != "" {
					return p.Empty{}, previewFailure{filepath.Join(run.Request.Workspace, check.Target), "headless", present.LiveLanguage(run, s.Lang)}
				}
				return p.Empty{}, ErrPreviewRefused
			}
			return p.Empty{}, s.openChecked(ctx, who, run, q.Item, batch[0])
		}
	}
	if headless {
		return p.Empty{}, ErrPreviewRefused
	}
	projector := present.NewRun(s.Lang, nil)
	var target, newest browser.Preview
	projector.Preview = func(item p.Item, receipt core.Event) string {
		kind, resolved := s.resolvePreview(ctx, run, item, receipt)
		if item.Kind != p.ItemEvidence && kind != "" && present.MadeResult(item.Detail.Tool) {
			newest = resolved
		}
		if kind != "" && item.ID == q.Item {
			target = resolved
		}
		return kind
	}
	for pos := uint64(0); pos < run.Sequence; {
		if err := ctx.Err(); err != nil {
			return p.Empty{}, err
		}
		_, batch, _, err := s.Engine.EventBatch(run.ID, pos)
		if err != nil {
			return p.Empty{}, err
		}
		if len(batch) == 0 {
			break
		}
		for _, event := range batch {
			for _, c := range projector.Apply(event) {
				if c.Item != nil && c.Item.ID == q.Item && c.Item.Kind == p.ItemEvidence && c.Item.Open != nil {
					target = newest
				}
			}
			pos = event.Sequence
			if target.URL != "" || target.MediaType != "" || target.Page != "" {
				if !who.Valid() {
					return p.Empty{}, control.ErrForbidden
				}
				return p.Empty{}, s.PreviewWindow(ctx, run.Request.Workspace, id, target)
			}
			if pos == run.Sequence {
				break
			}
		}
	}
	return p.Empty{}, ErrPreviewRefused
}
