package browser

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func workspaceStorage(parent, workspace string) (string, error) {
	dir := workspaceProfile(parent, workspace)
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !st.IsDir() || st.Mode().Perm() != 0700 {
		return "", errors.New("workspace browser storage is not private")
	}
	return dir, nil
}

func workspaceProfile(parent, workspace string) string {
	return filepath.Join(parent, fmt.Sprintf("workspace-%x", sha256.Sum256([]byte(workspace))))
}

func (p *Page) idleDuration() time.Duration {
	if p.window {
		return 15 * time.Minute
	}
	return pageIdle
}

func (m *Manager) lockBivProfile() (string, func() error, error) {
	dir := filepath.Join(m.root, "biv")
	unlock, err := lockWindowFolder(m.root, dir, dir)
	return dir, unlock, err
}

func lockWindowFolder(root, lease, data string) (_ func() error, err error) {
	parent, err := lockBrowserRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, parent.Close())
		}
	}()
	if err := os.Mkdir(data, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	st, err := os.Lstat(data)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() || st.Mode().Perm() != 0700 {
		return nil, errors.New("the Biv browser profile must be a private directory (0700)")
	}
	unlock, err := lockProfile(lease)
	if errors.Is(err, ErrProfileBusy) {
		err = errBrowserBusy
	}
	if err != nil {
		return nil, err
	}
	return func() error { return errors.Join(unlock(), parent.Close()) }, nil
}

func pageTarget(ctx context.Context, p *Page) (string, error) {
	if p.window {
		if err := p.conn.call(ctx, "", "Target.setDiscoverTargets", map[string]bool{"discover": true}, nil); err != nil {
			return "", err
		}
		for {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-p.conn.disconnected():
				return "", p.conn.failure()
			case event := <-p.conn.eventStream():
				if event.Method != "Target.targetCreated" && event.Method != "Target.targetInfoChanged" {
					continue
				}
				var params struct {
					TargetInfo struct {
						ID        string `json:"targetId"`
						Type, URL string
					}
				}
				if err := json.Unmarshal(event.Params, &params); err != nil {
					return "", err
				}
				if t := params.TargetInfo; t.Type == "page" && t.URL == "about:blank" {
					err := p.conn.call(ctx, "", "Target.setDiscoverTargets", map[string]bool{"discover": false}, nil)
					return t.ID, err
				}
			}
		}
	}
	var target struct {
		ID string `json:"targetId"`
	}
	err := p.conn.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank", "background": true}, &target)
	return target.ID, err
}

func handlePageEvent(p *Page, event packet) error {
	if p.window {
		p.gateMu.Lock()
		defer p.gateMu.Unlock()
		if event.SessionID == "" {
			return nil
		}
		if event.SessionID != p.mainSession() {
			if _, ok := p.workers[event.SessionID]; ok {
				return p.handle(event)
			}
			for _, s := range p.children {
				if s == event.SessionID {
					return p.handle(event)
				}
			}
			return nil
		}
	}
	return p.handle(event)
}

func (m *Manager) reopenWindow(ctx, lifetime context.Context, request OpenRequest, info *PageInfo) (bool, error) {
	handled := false
	err := m.action(ctx, request.Workspace, request.RunID, func(op context.Context, p *Page) error {
		if !p.window || p.Masked != (request.Masked && info.Mode == "fresh") ||
			request.Dev && (request.Loop || request.preview) && p.dataDir != workspaceProfile(filepath.Join(m.root, "biv"), request.Workspace) ||
			p.checked != nil && (info.Mode != p.mode || info.Origin != p.origin) ||
			p.Masked && p.kept != keptWindow(m, request.URL) {
			return nil
		}
		m.pagesMu.Lock()
		if m.pages[p.key] != p || !p.stopRun() {
			m.pagesMu.Unlock()
			err := p.close()
			handled = err != nil
			return err
		}
		p.runCtx = lifetime
		p.stopRun = context.AfterFunc(lifetime, func() { _ = p.close() })
		p.preview.Store(request.preview)
		m.pagesMu.Unlock()
		handled = true
		err := p.reopen(op, request, info)
		if err != nil {
			return errors.Join(err, p.close())
		}
		return nil
	})
	return handled, err
}

func (m *Manager) EndChecks(workspace, runID string) error {
	m.pagesMu.Lock()
	p := m.pages[pageKey(workspace, runID)]
	m.pagesMu.Unlock()
	return p.closeWindowIf(false)
}

func (m *Manager) retirePreview() error {
	m.pagesMu.Lock()
	var preview *Page
	for _, p := range m.pages {
		if p.preview.Load() {
			preview = p
			break
		}
	}
	m.pagesMu.Unlock()
	return preview.closeWindowIf(true)
}

func (p *Page) closeWindowIf(preview bool) error {
	if p == nil || !p.window || p.Masked {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.preview.Load() != preview {
		return nil
	}
	return p.close()
}

func (p *Page) reopen(ctx context.Context, request OpenRequest, info *PageInfo) error {
	if p.mode != info.Mode || p.origin != info.Origin {
		if _, err := loadDocument(ctx, p.conn, p.session, "data:text/html,", p.loads); err != nil {
			return err
		}
		if err := p.switchPolicy(ctx, info); err != nil {
			return err
		}
	}
	if p.window {
		p.gateMu.Lock()
		p.app = previewOrigin(request, info.Origin)
		p.checked = request.checked
		p.checkDevOwner = request.CheckDevOwner
		p.gateMu.Unlock()
	}
	if err := p.applyView(ctx, info.View); err != nil {
		return err
	}
	p.view = info.View
	p.blocked.Store(0)
	if err := p.openDocument(ctx, request, info); err != nil {
		return err
	}
	p.ev.Lock()
	p.navigated = true
	p.ev.Unlock()
	return nil
}

func (p *Page) switchPolicy(ctx context.Context, info *PageInfo) error {
	p.gateMu.Lock()
	defer p.gateMu.Unlock()
	if err := p.conn.call(ctx, "", "Target.detachFromTarget", map[string]string{"sessionId": p.session}, nil); err != nil {
		return err
	}
	p.mode, p.origin, p.console = info.Mode, info.Origin, &consoleLog{}
	p.ev.Lock()
	clear(p.children)
	clear(p.inflight)
	clear(p.requests)
	clear(p.idleLoads)
	p.loads = newLoadedDocuments()
	p.ev.Unlock()
	return p.attach(ctx, p.target)
}
