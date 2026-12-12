package browser

import (
	"context"
	"strings"

	"github.com/bivlabs/biv/core/internal/desktop/consent"
)

func (p *Page) siteSockets(ctx context.Context, session, origin string) error {
	params := map[string]any{"urls": []string{"ws://*", "wss://*"}}
	if origin != "" {
		params["urlPatterns"] = []map[string]any{
			{"urlPattern": "wss://" + strings.TrimPrefix(origin, "https://") + "/*", "block": false},
			{"urlPattern": "wss://*:*/*", "block": true}, {"urlPattern": "ws://*:*/*", "block": true},
		}
	}
	return p.conn.call(ctx, session, "Network.setBlockedURLs", params, nil)
}

func (p *Page) setSite(ctx context.Context, origin string) error {
	if p.authorized == origin {
		return nil
	}
	p.authorized = ""
	for session := range p.workers {
		if err := p.siteSockets(ctx, session, ""); err != nil && !cdpGone(err) {
			return err
		}
	}
	if err := p.siteSockets(ctx, p.mainSession(), origin); err != nil {
		return err
	}
	p.authorized = origin
	return nil
}

func (p *Page) committedSite(raw string) error {
	if !p.window {
		return nil
	}
	origin := siteOrigin(raw)
	if origin != "" && p.site.Store != nil && p.m.checkURL(raw, nil) == nil {
		r, err := p.site.Store.Get(p.ctx, consent.Subject{Kind: consent.Site, ID: origin})
		if err != nil {
			return err
		}
		if r.Decision == consent.Allow {
			return p.setSite(p.ctx, origin)
		}
	}
	return p.setSite(p.ctx, "")
}

func (p *Page) startWorker(session string) error {
	for _, c := range []struct {
		method string
		params any
	}{
		{"Network.enable", map[string]any{}},
		{"Fetch.enable", map[string]any{"patterns": []map[string]string{{"urlPattern": "*", "requestStage": "Request"}}, "handleAuthRequests": true}},
		{"Target.setAutoAttach", map[string]bool{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}},
	} {
		if err := p.conn.call(p.ctx, session, c.method, c.params, nil); err != nil {
			return err
		}
	}
	if err := p.siteSockets(p.ctx, session, p.authorized); err != nil {
		return err
	}
	if p.workers == nil {
		p.workers = make(map[string]string)
	}
	p.workers[session] = p.authorized
	return p.conn.call(p.ctx, session, "Runtime.runIfWaitingForDebugger", map[string]any{}, nil)
}
