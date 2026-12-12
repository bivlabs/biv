package browser

import (
	"encoding/json"
)

func (p *Page) publicRequest(session, frame, method, raw string) bool {
	if p.window && p.Masked {
		main := p.mainRequest(session, frame)
		origin := siteOrigin(raw)
		if (main || p.workers[session] == p.authorized) && p.authorized != "" && origin == p.authorized {
			return p.m.checkURL(raw, nil) == nil
		}
	}
	return p.m.allowRequest(method, raw, nil)
}

func (m *Manager) allowRequest(method, raw string, origins []string) bool {
	return (method == "GET" || method == "HEAD") && m.checkURL(raw, origins) == nil
}

func (p *Page) networkEvent(event packet) error {
	switch event.Method {
	case "Fetch.requestPaused":
		var value struct {
			ID       string           `json:"requestId"`
			Frame    string           `json:"frameId"`
			Resource string           `json:"resourceType"`
			Status   int              `json:"responseStatusCode"`
			Headers  []responseHeader `json:"responseHeaders"`
			Request  struct {
				URL    string `json:"url"`
				Method string `json:"method"`
			} `json:"request"`
		}
		if err := json.Unmarshal(event.Params, &value); err != nil {
			return err
		}
		if value.Status != 0 {
			if doc := p.checked; doc != nil && value.Resource == "Document" && p.mainRequest(event.SessionID, value.Frame) {
				return doc.release(p, event.SessionID, value.ID, p.app.source(value.Request.URL), value.Status)
			}
			return p.downloadResponse(event.SessionID, value.ID, value.Frame, value.Request.URL, value.Status, value.Headers)
		}
		method, params := "Fetch.continueRequest", map[string]any{"requestId": value.ID}
		allowed := false
		switch p.mode {
		case "dev":
			source := p.app.source(value.Request.URL)
			virtual := source != value.Request.URL
			if virtual {
				params["url"] = source
				value.Request.URL = source
			}
			allowed = p.allowDev(value.Request.URL)
			if p.app.local != "" && value.Resource == "Document" && p.mainRequest(event.SessionID, value.Frame) {
				allowed = allowed && (virtual || value.Request.URL == "data:text/html,")
			}
			if allowed && p.checkDevOwner != nil {
				if value.Resource == "Document" || IsDevURL(value.Request.URL) {
					allowed = ownedDevDocument(p.ctx, p, value.Request.URL)
				}
			}
			if doc := p.checked; doc != nil && value.Resource == "Document" && p.mainRequest(event.SessionID, value.Frame) {
				allowed = allowed && value.Request.URL == doc.url && value.Request.Method == "GET"
				if !allowed {
					reason := ErrPreviewRedirect
					if value.Request.URL == doc.url {
						reason = ErrPreviewServer
					}
					doc.failure.CompareAndSwap(nil, &reason)
				}
				params["interceptResponse"] = true
			}
		case "fresh":
			if p.window && value.Resource == "Document" && p.mainRequest(event.SessionID, value.Frame) {
				p.navigation++
			}
			if p.authorized != "" && p.mainRequest(event.SessionID, value.Frame) && value.Resource == "Document" && siteOrigin(value.Request.URL) != p.authorized {
				if err := p.setSite(p.ctx, ""); err != nil {
					return err
				}
			}
			allowed = p.publicRequest(event.SessionID, value.Frame, value.Request.Method, value.Request.URL)
			if p.kept != "" && value.Resource == "Document" && p.mainRequest(event.SessionID, value.Frame) && siteOrigin(value.Request.URL) != p.kept {
				allowed = false
			}
			if p.downloadDir != "" && p.authorized != "" && p.authorized == siteOrigin(value.Request.URL) && p.mainRequest(event.SessionID, value.Frame) {
				params["interceptResponse"] = true
			}
		}
		if !allowed {
			p.blocked.Add(1)
			method, params["errorReason"] = "Fetch.failRequest", "BlockedByClient"
			if p.mode == "dev" {
				p.console.add(ConsoleEntry{Kind: "request_refused", Level: "error", URL: value.Request.URL,
					Text: value.Request.Method + " refused: outside the dev server's origin"})
			}
		}
		return p.conn.call(p.ctx, event.SessionID, method, params, nil)
	case "Fetch.authRequired":
		if p.Masked && p.window {
			p.ev.Lock()
			p.authHint = true
			p.ev.Unlock()
		}
		var value struct {
			ID string `json:"requestId"`
		}
		if err := json.Unmarshal(event.Params, &value); err != nil {
			return err
		}
		p.blocked.Add(1)
		return p.conn.call(p.ctx, event.SessionID, "Fetch.continueWithAuth", map[string]any{
			"requestId": value.ID, "authChallengeResponse": map[string]any{"response": "CancelAuth"},
		}, nil)
	case "Page.javascriptDialogOpening":
		if ok, err := p.captureDialog(event); ok || err != nil {
			return err
		}
		p.blocked.Add(1)
		if p.mode == "dev" {
			var value struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			}
			if err := json.Unmarshal(event.Params, &value); err != nil {
				return err
			}
			p.console.add(ConsoleEntry{Kind: "dialog", Level: "warning", Text: value.Type + " dismissed: " + value.Message})
		}
		return p.conn.call(p.ctx, event.SessionID, "Page.handleJavaScriptDialog", map[string]any{"accept": false}, nil)

	}
	return nil
}

func (p *Page) mainRequest(session, frame string) bool {
	p.ev.Lock()
	defer p.ev.Unlock()
	return session == p.session && frame != "" && frame == p.mainFrame
}
