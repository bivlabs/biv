package browser

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

var irreversibleLabel = regexp.MustCompile(`(?i)\b(send|post|publish|submit payment|pay|purchase|buy|delete|remove|erase)\b|보내|전송|발송|게시|발행|결제|구매|지불|삭제|지우`)

type Impact struct {
	Origin, Role, Name, Form, Document string
	Backend                            int
	Navigation                         uint64
}

func (i Impact) checkPayment() error {
	if provider.SubscriptionAccountOrigin(i.Origin) && tools.PaymentControl(i.Name+" "+i.Form) {
		return tools.ErrSubscriptionPurchase
	}
	return nil
}

func (i Impact) Assessment() tools.Assessment {
	if i.Origin == "" || i.Role != "dialog_accept" && !irreversibleLabel.MatchString(i.Name+" "+i.Form) && !tools.PaymentControl(i.Name+" "+i.Form) {
		return tools.Assessment{}
	}
	return tools.Assessment{Actions: []tools.Action{{Class: "browser_irreversible", Summary: "Confirm this website action",
		Targets: []tools.ActionTarget{{Kind: "url", Value: i.Origin}, {Kind: "control", Value: i.Role + " " + i.Name}, {Kind: "form", Value: i.Form}, {Kind: "element", Value: fmt.Sprintf("%s:%d", i.Document, i.Backend)}}}}}
}

func (m *Manager) Impact(ctx context.Context, workspace, run string, req ActRequest) (out Impact, err error) {
	err = m.action(ctx, workspace, run, func(ctx context.Context, p *Page) error {
		if !p.Masked || !p.window {
			return nil
		}
		out, err = p.impact(ctx, req)
		return err
	})
	return out, err
}

func (p *Page) impact(ctx context.Context, req ActRequest) (Impact, error) {
	p.gateMu.Lock()
	nav := p.navigation
	p.gateMu.Unlock()
	if d := p.pendingDialog(); d.Origin != "" {
		if req.Action != "dialog_accept" && req.Action != "dialog_dismiss" {
			return Impact{}, errors.New("answer the open page dialog first")
		}
		return Impact{Origin: d.Origin, Role: req.Action, Name: d.Kind, Document: fmt.Sprintf("dialog-%d", d.ID), Navigation: nav}, nil
	}
	if req.Action == "dialog_accept" || req.Action == "dialog_dismiss" {
		return Impact{}, errors.New("there is no open page dialog")
	}
	where, err := p.documentLocation(ctx)
	if err != nil {
		return Impact{}, err
	}
	if err := p.m.checkURL(where.URL, nil); err != nil {
		return Impact{}, err
	}
	i := Impact{Origin: siteOrigin(where.URL), Navigation: nav}
	if i.Origin == "" {
		return Impact{}, errors.New("a public action needs an HTTPS page")
	}
	p.ev.Lock()
	i.Document = p.document
	p.ev.Unlock()
	if req.Ref == "" {
		if req.Action != "scroll" {
			return Impact{}, errors.New("choose an element ref on the public page")
		}
		return i, nil
	}
	t, err := p.resolve(req.Ref)
	if err != nil {
		return Impact{}, err
	}
	if t.Frame != "" || t.Session != p.mainSession() {
		return Impact{}, errors.New("open the frame as its own page before acting on it")
	}
	secret, err := secretNode(ctx, p.conn, t.Session, t.Backend)
	if err != nil {
		return Impact{}, err
	}
	if t.secret || secret {
		return Impact{}, errors.New("the user types this field during the sign-in handoff")
	}
	i.Backend = t.Backend
	var tree struct {
		Nodes []axNode `json:"nodes"`
	}
	if err := p.conn.call(ctx, t.Session, "Accessibility.getPartialAXTree", map[string]any{"backendNodeId": t.Backend, "fetchRelatives": false}, &tree); err != nil {
		return Impact{}, err
	}
	for _, n := range tree.Nodes {
		if n.Backend == t.Backend && !n.Ignored {
			i.Role, i.Name = n.Role.text(), n.Name.text()
			break
		}
	}
	if i.Role == "" {
		return Impact{}, ErrStaleRef
	}
	if req.Submit || req.Action == "click" || req.Action == "key" && strings.HasSuffix(req.Key, "Enter") {
		if err := p.callNodes(ctx, formSubmitLabels, req.Action == "click", []int{t.Backend}, &i.Form); err != nil {
			return Impact{}, err
		}
	}
	return i, nil
}

const formSubmitLabels = `function(click, el) {
  if (!el.form || (click && el.type !== "submit" && el.type !== "image")) return "";
  return Array.from(el.form.elements).filter(e => e.type === "submit" || e.type === "image")
    .map(e => e.getAttribute("aria-label") || e.innerText || e.value || e.alt || "").join(" ");
}`
