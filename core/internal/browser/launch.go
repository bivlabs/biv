package browser

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

const (
	pageIdle      = 2 * time.Minute
	actionTimeout = 35 * time.Second
)

func pageKey(workspace, runID string) string { return workspace + "\x00" + runID }

func (m *Manager) Open(ctx context.Context, request OpenRequest) (info PageInfo, err error) {
	return m.open(ctx, ctx, request)
}

func (m *Manager) open(ctx, lifetime context.Context, request OpenRequest) (info PageInfo, err error) {
	info.RequestedURL, info.OpenedAt = request.URL, time.Now().UTC()
	info.Mode = "fresh"
	switch {
	case request.HTML != "" || request.document != "":
		info.Mode, info.RequestedURL = "local", ""
	case request.Dev:
		info.Mode = "dev"
	}
	masked := request.Masked && info.Mode != "dev" && info.Mode != "local"
	if masked {
		info.RequestedURL = MaskURL(request.URL)
	}
	if (request.URL == "") == (request.HTML == "" && request.document == "") || request.Dev && request.URL == "" {
		return info, errors.New("browser_open needs exactly one of url or path")
	}
	if request.HTML != "" && (len(request.HTML) > 1<<20 || !utf8.ValidString(request.HTML)) {
		return info, errors.New("local pages must be UTF-8 HTML up to 1 MiB")
	}
	if request.Dev {
		if info.Origin, _, err = DevTarget(request.URL); err != nil {
			return info, err
		}
	} else if request.URL != "" {
		if err := m.checkURL(request.URL, nil); err != nil {
			return info, err
		}
	}
	view, err := View{Size: "desktop", Width: 1280, Height: 800, Scale: 1, Theme: "light"}.with(request.Size, request.Theme)
	if err != nil {
		return info, err
	}
	info.View = view
	if request.Visible {
		if info.Mode == "fresh" && !masked {
			return info, errors.New("visible pages require dev or local mode")
		}
		if handled, err := m.reopenWindow(ctx, lifetime, request, &info); handled {
			return info, err
		}
	} else if request.Loop && request.Dev {
		handled := false
		err := m.action(ctx, request.Workspace, request.RunID, func(op context.Context, p *Page) error {
			if p.window || p.mode != "dev" || p.origin != info.Origin {
				return nil
			}
			handled = true
			return p.reopen(op, request, &info)
		})
		if handled {
			return info, err
		}
	}
	m.closePage(request.Workspace, request.RunID)
	var executable string
	if request.Visible && masked || request.Loop && m.Installed {
		path, download, err := m.ResolveLoopExecutable(ctx)
		if err != nil {
			return info, err
		}
		executable = path
		if download != nil {
			if err := request.Site.Notice.Emit("browser_downloaded", "", ""); err != nil {
				return info, err
			}
			info.Notice = fmt.Sprintf("Downloaded %s %s.", download.Name, download.Version)
		}
		if err := os.MkdirAll(m.root, 0700); err != nil {
			return info, err
		}
	} else if request.preview {
		if executable, err = PreviewExecutable(ctx, m); err != nil {
			return info, err
		}
		if err = os.MkdirAll(m.root, 0700); err != nil {
			return info, err
		}
	} else {
		config, err := m.Configuration()
		if err != nil {
			return info, err
		}
		executable = config.Executable
	}
	op, cancelOp := context.WithTimeout(ctx, actionTimeout)
	defer cancelOp()
	stop := context.AfterFunc(m.ctx, cancelOp)
	defer stop()
	owner := admission.Owner{
		Workspace: request.Workspace, RunID: request.RunID, RequestID: request.RequestID,
		Interactive: request.Interactive,
	}
	var unlock func() error
	if request.Visible {
		if err := m.retirePreview(); err != nil {
			return info, err
		}
		owner.ExclusiveKey, request.kept, unlock, err = lockWindow(m, request, masked)
		if err != nil {
			return info, err
		}
		if !masked && (request.Loop || request.preview) {
			owner.ExclusiveKey, err = workspaceStorage(owner.ExclusiveKey, request.Workspace)
			if err != nil {
				return info, errors.Join(err, unlock())
			}
			if doc := request.checked; doc != nil {
				if err := doc.verifyStorage(owner.ExclusiveKey); err != nil {
					return info, errors.Join(err, unlock())
				}
			}
		}
	}
	release, err := m.pool.Acquire(op, owner)
	if err != nil {
		if unlock != nil {
			err = errors.Join(err, unlock())
		}
		return info, err
	}
	err = m.openLeased(lifetime, op, request, &info, executable, owner.ExclusiveKey, unlock, release, 0, nil)
	return info, err
}

func (m *Manager) openLeased(runCtx, op context.Context, request OpenRequest, info *PageInfo, executable, dir string,
	unlock func() error, release func(), generation int, snapshot *Snapshot) (err error) {
	masked := request.Masked && info.Mode == "fresh"
	p := &Page{m: m, key: pageKey(request.Workspace, request.RunID), mode: info.Mode, origin: info.Origin, kept: request.kept,
		executable: executable, runCtx: runCtx, release: release, window: request.Visible, Masked: masked, dataDir: dir, unlock: unlock, visits: request.Visits,
		view: info.View, app: previewOrigin(request, info.Origin), checked: request.checked, checkDevOwner: request.CheckDevOwner, changed: make(chan struct{}), children: make(map[string]string),
		inflight: make(map[string]bool), idleLoads: make(map[string]bool), loads: newLoadedDocuments(),
		requests: make(map[string]string), console: &consoleLog{}, loopDone: make(chan struct{})}
	p.preview.Store(request.preview)
	if masked && request.Visible {
		p.site = request.Site
		if request.SaveDownloads {
			p.downloadDir = request.Workspace
		}
	}
	p.ctx, p.cancel = context.WithCancel(m.ctx)
	defer func() {
		if err != nil {
			err = errors.Join(err, p.close())
		}
	}()
	if !p.window {
		if p.dataDir, err = os.MkdirTemp("", "biv-core-page-"); err != nil {
			close(p.loopDone)
			return err
		}
	}
	args := []string{"--remote-debugging-pipe", "--user-data-dir=" + p.dataDir,
		"--no-first-run", "--no-default-browser-check", "--disable-background-networking",
		"--disable-sync", "--disable-component-update", "--disable-extensions",
		"--disable-default-apps", "--disable-quic"}
	if p.window && !p.Masked {
		address, err := m.proxy.address()
		if err != nil {
			close(p.loopDone)
			return err
		}
		args = append(args, "--proxy-server=http://"+address, "--proxy-bypass-list=<-loopback>;localhost;127.0.0.1")
	} else {
		args = append(args, "--no-proxy-server")
	}
	args = append(args, "--hide-scrollbars", mockKeychain)
	if !p.window {
		args = append([]string{"--headless=new"}, args...)
	} else {
		args = append(args, "--force-color-profile=srgb")
	}
	switch {
	case p.mode == "local" && !p.window:
		args = append(args, "--host-resolver-rules=MAP * ~NOTFOUND")
	case p.window && !p.Masked:
		args = append(args, "--disable-smooth-scrolling")
	case p.mode == "dev":
		args = append(args, devResolverRules, "--disable-smooth-scrolling")
	}
	if p.conn, err = m.launch(p.ctx, executable, append(args, "about:blank")); err != nil {
		close(p.loopDone)
		return err
	}
	target, err := pageTarget(op, p)
	if err != nil {
		close(p.loopDone)
		return err
	}
	go p.loop()
	if err := p.attach(op, target); err != nil {
		return err
	}
	if err := p.openDocument(op, request, info); err != nil {
		return err
	}
	if snapshot != nil {
		p.snap = &snapshotState{gen: generation}
		if *snapshot, err = p.snapshot(op, SnapshotRequest{}); err != nil {
			return err
		}
	}
	m.pagesMu.Lock()
	defer m.pagesMu.Unlock()
	if err := op.Err(); err != nil {
		return err
	}
	if err := m.ctx.Err(); err != nil {
		return err
	}
	if m.pages == nil {
		m.pages = make(map[string]*Page)
	}
	m.pages[p.key] = p
	p.idle = time.AfterFunc(p.idleDuration(), func() { _ = p.close() })
	p.stopRun = context.AfterFunc(runCtx, func() { _ = p.close() })
	return nil
}

func (p *Page) openDocument(op context.Context, request OpenRequest, info *PageInfo) error {
	p.ev.Lock()
	previous := p.document
	p.ev.Unlock()
	var err error
	if request.document != "" {
		_, err = loadDocument(op, p.conn, p.session, request.document, p.loads)
		info.Settled = err == nil
	} else if p.mode == "local" {
		err = p.setContent(op, request.HTML)
		info.Settled = err == nil
	} else {
		info.Settled, err = p.navigate(op, p.app.address(request.URL))
	}
	if err != nil {
		return err
	}
	state, err := p.documentLocation(op)
	if err != nil {
		return err
	}
	info.URL, info.Title, info.Blocked = state.URL, state.Title, int(p.blocked.Load())
	if p.Masked {
		info.URL = MaskURL(state.URL)
	}
	switch {
	case p.mode == "fresh":
		if err := p.m.checkURL(state.URL, keptOrigins(p.kept)); err != nil {
			return err
		}
		p.visits.Record(state.URL)
	case p.mode == "dev" && (!p.allowDev(info.URL) || !ownedDevDocument(op, p, info.URL)):
		return errors.New("the dev-server page left its origin")
	}
	if request.Loop && request.Dev && info.Settled && info.URL == request.URL {
		p.ev.Lock()
		loader := p.document
		p.ev.Unlock()
		if loader != "" && loader != previous {
			var body struct {
				Content       string
				Base64Encoded bool
			}
			if err := p.conn.call(op, p.session, "Page.getResourceContent", map[string]string{"frameId": p.mainFrame, "url": p.app.address(info.URL)}, &body); err == nil && body.Content != "" && len(body.Content) <= 8<<20 {
				data := []byte(body.Content)
				if body.Base64Encoded {
					data, err = base64.StdEncoding.DecodeString(body.Content)
				}
				p.ev.Lock()
				if err == nil && p.document == loader {
					info.DocumentSHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
				}
				p.ev.Unlock()
			}
		}
		if p.window && info.DocumentSHA256 != "" && p.app.local != "" {
			info.StateLocator, err = stateLocator(p.dataDir, true)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *Page) close() error {
	p.closeOnce.Do(func() {
		p.m.pagesMu.Lock()
		if p.idle != nil {
			p.idle.Stop()
		}
		if p.stopRun != nil {
			p.stopRun()
		}
		if p.m.pages[p.key] == p {
			delete(p.m.pages, p.key)
		}
		p.m.pagesMu.Unlock()
		if p.conn != nil {
			p.closeErr = p.conn.Close()
		}
		p.cancel()
		<-p.loopDone
		if p.unlock != nil {
			p.closeErr = errors.Join(p.closeErr, p.unlock())
		} else if !p.window && p.dataDir != "" {
			p.closeErr = errors.Join(p.closeErr, os.RemoveAll(p.dataDir))
		}
		if p.release != nil {
			p.release()
		}
	})
	return p.closeErr
}

func (m *Manager) closePage(workspace, runID string) {
	m.pagesMu.Lock()
	p := m.pages[pageKey(workspace, runID)]
	m.pagesMu.Unlock()
	if p != nil {
		_ = p.close()
	}
}

func (m *Manager) action(ctx context.Context, workspace, runID string, fn func(context.Context, *Page) error) error {
	m.pagesMu.Lock()
	p := m.pages[pageKey(workspace, runID)]
	m.pagesMu.Unlock()
	if p == nil {
		return ErrNoPage
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctx.Err() != nil {
		return ErrNoPage
	}
	p.idle.Reset(p.idleDuration())
	op, cancel := context.WithTimeout(ctx, actionTimeout)
	defer cancel()
	stop := context.AfterFunc(p.ctx, cancel)
	defer stop()
	err := fn(op, p)
	if p.ctx.Err() != nil && err != nil {
		return errors.Join(ErrNoPage, err)
	}
	return err
}
