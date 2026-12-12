package service

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/agent/artifactcheck"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	p "github.com/bivlabs/biv/core/protocol"
)

func verifiedCheck(e core.Event) (artifactcheck.Receipt, string) {
	if v := e.CompletionVerdict; v != nil && !v.Repair {
		for _, check := range v.Checks {
			kind, _ := previewType(check.Target)
			if check.Outcome == "pass" && check.Sequence > check.LastWrite && check.Sequence <= e.Sequence && len(check.Digest) == 64 && filepath.IsLocal(check.Target) && kind != "" {
				return check, kind
			}
		}
	}
	return artifactcheck.Receipt{}, ""
}

type previewFailure struct {
	path, reason string
	lang         present.Lang
}

func (e previewFailure) Unwrap() error { return ErrPreviewRefused }
func (e previewFailure) Error() string {
	if e.reason == "headless" {
		return e.path
	}
	en, ko := "The checked file is no longer available.", "확인한 파일을 열 수 없어요."
	switch e.reason {
	case "changed":
		en, ko = "The content changed after it was checked.", "확인한 뒤 내용이 바뀌었어요."
	case "server":
		en, ko = "The checked server is no longer available.", "확인한 서버에 다시 연결할 수 없어요."
	case "redirect":
		en, ko = "The checked address redirects elsewhere.", "확인한 주소가 다른 곳으로 연결돼요."
	case "browser":
		en, ko = "The preview window could not open.", "미리보기 창을 열 수 없어요."
	case "state":
		en, ko = "The checked app's saved state is no longer available.", "확인했던 앱의 저장 상태를 다시 열 수 없어요."
	}
	if e.lang == present.Korean {
		return e.path + ": " + ko
	}
	return e.path + ": " + en
}

func (s *Threads) openChecked(ctx context.Context, who control.Principal, run core.Run, id p.ItemID, e core.Event) error {
	check, kind := verifiedCheck(e)
	if kind == "" || run.State != core.Completed {
		return ErrPreviewRefused
	}
	ws := run.Request.Workspace
	fail := func(why string) error {
		return previewFailure{filepath.Join(ws, check.Target), why, present.LiveLanguage(run, s.Lang)}
	}
	data, err := core.PreviewFile(s.Engine, ws, check.Target, 8<<20)
	if err != nil {
		return fail("file")
	}
	if artifactcheck.Digest(data) != check.Digest {
		return fail("changed")
	}
	actual, target := filePreviewBytes(ws, check.Target, data)
	if actual != kind {
		return fail("file")
	}
	if kind == "page" {
		a, err := s.checkedPage(ctx, run, check)
		if err != nil {
			return fail("server")
		}
		if a.Page.URL != a.Page.RequestedURL || a.URL != a.Page.URL {
			return fail("redirect")
		}
		address := a.URL
		verifyOwner := func(ctx context.Context) error {
			if k, _ := s.devPreview(ctx, run, address, a.Server.ProcessID); k == "" {
				return ErrPreviewRefused
			}
			return nil
		}
		if err := browser.CheckPreviewResponse(ctx, address, data, verifyOwner); err != nil {
			return fail(previewReason(err))
		}
		if a.Page.StateLocator == "" {
			return fail("state")
		}
		target = browser.Preview{URL: address, Data: data, CheckOwner: verifyOwner, StateLocator: a.Page.StateLocator}
	}
	target.ResultID, target.Version = string(id), check.Digest
	if _, err := s.PreviewResolver.Executable(ctx); err != nil {
		return fail("browser")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	automatic, _ := ctx.Value(automaticPreviewKey{}).(bool)
	if !s.Checks.Run(who, run) || !who.Valid() || run.Attendance == p.Attended && !trustedPreview(ctx, who, run, automatic) {
		return control.ErrForbidden
	}
	if err := s.PreviewWindow(ctx, ws, string(run.ID), target); err != nil {
		return fail(previewReason(err))
	}
	return nil
}

func (s *Threads) checkedPage(ctx context.Context, run core.Run, check artifactcheck.Receipt) (*core.BrowserAction, error) {
	var page *core.BrowserAction
	for pos := uint64(0); pos < check.Sequence; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		_, events, _, err := s.Engine.EventBatch(run.ID, pos)
		if err != nil || len(events) == 0 {
			break
		}
		for _, event := range events {
			pos = event.Sequence
			a := event.BrowserAction
			if a != nil && a.Action == "open" {
				page = a
			}
			if pos == check.Sequence {
				if a != nil && a.Wait != nil && a.Wait.Met && page != nil && page.Error == "" && page.Page != nil &&
					page.Page.Mode == "dev" && page.Page.Settled && page.Page.DocumentSHA256 == check.Digest && a.Wait.URL == page.URL &&
					page.Server != nil && page.Server.RunID == string(run.ID) {
					return page, nil
				}
				return nil, ErrPreviewRefused
			}
		}
	}
	return nil, ErrPreviewRefused
}

func previewReason(err error) string {
	switch {
	case errors.Is(err, browser.ErrPreviewState):
		return "state"
	case errors.Is(err, browser.ErrPreviewChanged):
		return "changed"
	case errors.Is(err, browser.ErrPreviewRedirect):
		return "redirect"
	case errors.Is(err, browser.ErrPreviewServer):
		return "server"
	}
	return "browser"
}
