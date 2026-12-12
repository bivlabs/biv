package browser

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

func MaskURL(raw string) string {
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		return raw[:i]
	}
	return raw
}

func (m *Manager) PageMasked(workspace, runID string) bool {
	m.pagesMu.Lock()
	defer m.pagesMu.Unlock()
	p := m.pages[pageKey(workspace, runID)]
	return p != nil && p.Masked
}

type PageKind uint8

const (
	UnknownPage PageKind = iota
	PublicPage
	DevelopmentPage
)

func (m *Manager) LivePageKind(workspace, runID string) PageKind {
	if m == nil {
		return UnknownPage
	}
	key := pageKey(workspace, runID)
	m.pagesMu.Lock()
	p := m.pages[key]
	m.pagesMu.Unlock()
	if p != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		m.pagesMu.Lock()
		live := m.pages[key] == p && !p.preview.Load() && p.ctx.Err() == nil
		m.pagesMu.Unlock()
		if live {
			switch p.mode {
			case "dev":
				if p.checkDevOwner != nil {
					ctx, cancel := context.WithTimeout(p.ctx, actionTimeout)
					defer cancel()
					if !liveOwnedDev(ctx, p) {
						return UnknownPage
					}
				}
				return DevelopmentPage
			case "fresh":
				return PublicPage
			}
		}
	}
	return UnknownPage
}

const maskStyle = `(() => {
const sheet = new CSSStyleSheet();
sheet.replaceSync(String.raw` + "`" + `
:is([autocomplete~="one-time-code" i], [autocomplete~="current-password" i],
    [autocomplete~="new-password" i], [autocomplete^="cc-" i],
    [autocomplete*=" cc-" i], [autocomplete*="\9 cc-" i], [autocomplete*="\a cc-" i],
    [autocomplete*="\c cc-" i], [autocomplete*="\d cc-" i]) {
  color: transparent !important; -webkit-text-fill-color: transparent !important;
  text-shadow: none !important; caret-color: transparent !important;
  -webkit-text-security: disc !important;
}` + "`" + `);
document.adoptedStyleSheets = [...document.adoptedStyleSheets, sheet];
})()`

func installMaskStyle(ctx context.Context, conn driver, session string) error {
	return conn.call(ctx, session, "Page.addScriptToEvaluateOnNewDocument", map[string]any{
		"source": maskStyle, "worldName": "biv-core-mask", "runImmediately": true,
	}, nil)
}

func secretNode(ctx context.Context, conn driver, session string, backend int) (bool, error) {
	var reply struct {
		Node struct {
			LocalName  string   `json:"localName"`
			Attributes []string `json:"attributes"`
		} `json:"node"`
	}
	err := conn.call(ctx, session, "DOM.describeNode", map[string]any{"backendNodeId": backend, "depth": 0}, &reply)
	if err != nil {
		return false, err
	}
	attrs := reply.Node.Attributes
	for i := 0; i+1 < len(attrs); i += 2 {
		switch strings.ToLower(attrs[i]) {
		case "type":
			if reply.Node.LocalName == "input" && strings.EqualFold(attrs[i+1], "password") {
				return true, nil
			}
		case "autocomplete":
			for token := range strings.FieldsSeq(strings.ToLower(attrs[i+1])) {
				if token == "one-time-code" || strings.HasPrefix(token, "cc-") || token == "current-password" || token == "new-password" {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

func maskDocument(ctx context.Context, conn driver, doc frameDoc) error {
	for _, n := range doc.nodes {
		for i, prop := range n.Properties {
			if prop.Name == "url" {
				n.Properties[i].Value.Value, _ = json.Marshal(MaskURL(prop.Value.text()))
			}
		}
		if n.Backend == 0 {
			continue
		}
		secret, err := secretNode(ctx, conn, doc.session, n.Backend)
		if err != nil {
			return errors.New("could not check this frame for secret fields; read the page again")
		}
		if secret {
			if v := n.Value.text(); v != "" && strings.Contains(n.Name.text(), v) {
				name, _ := json.Marshal(strings.ReplaceAll(n.Name.text(), v, "[hidden]"))
				n.Name = &axValue{Value: name}
			}
			n.secret, n.ChildIDs = true, nil
			n.Value = nil
		}
	}
	return nil
}

func maskedText(ctx context.Context, p *Page) (PageText, error) {
	doc, err := p.axTree(ctx, p.session, map[string]any{})
	if err != nil {
		return PageText{}, err
	}
	where, err := p.location(ctx)
	if err != nil {
		return PageText{}, err
	}
	result := PageText{URL: where.URL, Title: where.Title, Source: "body"}
	root := doc.root
	var landmark func(string) bool
	landmark = func(id string) bool {
		n := doc.nodes[id]
		if n == nil {
			return false
		}
		if role := n.Role.text(); role == "main" || role == "article" {
			root, result.Source = id, role
			return true
		}
		for _, child := range n.ChildIDs {
			if landmark(child) {
				return true
			}
		}
		return false
	}
	landmark(root)
	var out strings.Builder
	var walk func(string)
	walk = func(id string) {
		n := doc.nodes[id]
		if n == nil || out.Len() > MaxTextBytes {
			return
		}
		var text string
		switch {
		case n.secret:
			text = "[hidden]"
		case n.Role.text() == "StaticText":
			text = n.Name.text()
		default:
			for _, child := range n.ChildIDs {
				walk(child)
			}
		}
		if text != "" {
			if out.Len() > 0 {
				out.WriteByte('\n')
			}
			out.WriteString(text)
		}
	}
	walk(root)
	result.Text = out.String()
	return result, nil
}
