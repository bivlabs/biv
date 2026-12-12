package desktoptools

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode"

	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/desktop/consent"
	"github.com/bivlabs/biv/core/internal/desktop/screen"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

type Question func(context.Context, provider.ToolCall) (string, error)
type Handlers struct {
	Turn     *desktop.Turn
	Consent  *consent.Store
	Question Question
	Put      desktop.PutImage
	Attach   func(string, images.Ref)
	mu       sync.Mutex
}

func (q Question) ask(ctx context.Context, prompt, yes, no string) (bool, error) {
	if q == nil {
		return false, errors.New("computer permission question unavailable")
	}
	spec := decisions.QuestionSpec{Title: "Computer permission", Prompt: prompt, Required: true, Options: []decisions.QuestionOption{{ID: "allow", Label: yes}, {ID: "deny", Label: no}}}
	body, err := json.Marshal(spec)
	if err != nil {
		return false, err
	}
	raw, err := q(ctx, provider.ToolCall{ID: "computer-" + rand.Text(), Name: "ask_user", Arguments: body})
	if err != nil {
		return false, err
	}
	var a decisions.QuestionAnswer
	if err = json.Unmarshal([]byte(raw), &a); err != nil {
		return false, err
	}
	if a.Skipped || a.Text != "" || len(a.Choices) != 1 {
		return false, errors.New("no computer permission decision was selected")
	}
	switch a.Choices[0] {
	case "allow":
		return true, nil
	case "deny":
		return false, nil
	}
	return false, errors.New("unknown computer permission decision")
}

func (h *Handlers) decision(ctx context.Context, id string) (consent.Record, error) {
	if h.Consent == nil {
		return consent.Record{}, errors.New("computer consent store unavailable")
	}
	return h.Consent.Get(ctx, consent.Subject{Kind: consent.App, ID: id})
}

func forbidden(c *desktop.Client, id string) (bool, error) {
	hosts := c.Hosts()
	if len(hosts) == 0 {
		return true, errors.New("Biv could not tell which app it runs in, so it controls no app.")
	}
	return desktop.NeverControl(id, hosts), nil
}

func (h *Handlers) authorize(ctx context.Context, id string, act bool) (*desktop.Client, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if act {
		if err := h.Turn.CheckAct(); err != nil {
			return nil, err
		}
	}
	refused := fmt.Errorf("Biv may not control %s", id)
	if desktop.NeverControl(id, nil) {
		return nil, errors.Join(refused, h.Turn.Notice.Emit("app_refused", id, ""))
	}
	r, err := h.decision(ctx, id)
	if err != nil {
		return nil, err
	}
	if r.Decision == consent.Deny {
		return nil, refused
	}
	c, err := h.Turn.Client(ctx, act)
	if err != nil {
		return nil, err
	}
	if never, err := forbidden(c, id); err != nil || never {
		return nil, errors.Join(refused, err, h.Turn.Notice.Emit("app_refused", id, ""))
	}
	list, err := c.Apps(ctx)
	if err != nil {
		return nil, err
	}
	for _, app := range list {
		if app.BundleID != id {
			continue
		}
		if strings.ContainsFunc(id, func(r rune) bool { return !unicode.IsPrint(r) || unicode.IsSpace(r) }) {
			return nil, errors.New("invalid app bundle ID")
		}
		app.Name = strings.Join(strings.FieldsFunc(app.Name, func(r rune) bool {
			return !unicode.IsPrint(r) || unicode.IsSpace(r)
		}), " ")
		if app.Name == "" {
			app.Name = id
		}
		if r.Decision == consent.Allow {
			return c, h.Turn.SetApp(c, app)
		}
		yes, err := h.Question.ask(screen.Question(ctx, "app_asked", app.Name), "Biv wants to use "+app.Name+" for you. Allow?", "Allow", "Don't allow")
		if err != nil {
			return nil, err
		}
		d := consent.Deny
		if yes {
			d = consent.Allow
		}
		if err = h.Consent.Set(ctx, r, d); err != nil {
			return nil, err
		}
		if err := h.Turn.Notice.Emit("app_answered", app.Name, string(d)); err != nil {
			return nil, err
		}
		if !yes {
			return nil, refused
		}
		return c, h.Turn.SetApp(c, app)
	}
	return nil, errors.New("That app is not running.")
}

type targetKey struct{}

var irreversible = regexp.MustCompile(`(?i)\b(send|post|publish|submit|pay|buy|purchase|order|checkout|delete|remove|erase)\b|보내기|전송|게시|올리기|결제|구매|주문|삭제|지우기`)

func assessment(t desktop.Target) tools.Assessment {
	label := strings.TrimSpace(t.Title + " " + t.Description)
	if !t.SecureField && !strings.EqualFold(t.Subrole, "AXSecureTextField") && !irreversible.MatchString(label) && !tools.PaymentControl(label) {
		return tools.Assessment{}
	}
	targets := []tools.ActionTarget{{Kind: "app", Value: t.BundleID}, {Kind: "label", Value: label}, {Kind: "identifier", Value: t.Identifier}}
	if t.Origin != "" {
		targets = append(targets, tools.ActionTarget{Kind: "url", Value: t.Origin})
	}
	return tools.Assessment{Actions: []tools.Action{{Class: "computer_irreversible", Summary: "Perform a potentially irreversible computer action", Targets: targets}}}
}

func (h *Handlers) run(ctx context.Context, call provider.ToolCall) (string, error) {
	switch call.Name {
	case apps:
		c, err := h.Turn.Client(ctx, false)
		if err != nil {
			return "", err
		}
		list, err := c.Apps(ctx)
		if err != nil {
			return "", err
		}
		type entry struct {
			desktop.App
			NeverControl bool `json:"never_control"`
		}
		results := make([]entry, 0, len(list))
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, app := range list {
			never, err := forbidden(c, app.BundleID)
			if err != nil {
				return "", err
			}
			if !never {
				r, err := h.decision(ctx, app.BundleID)
				if err != nil {
					return "", err
				}
				never = r.Decision == consent.Deny
			}
			results = append(results, entry{app, never})
		}
		return encode(struct {
			Apps []entry `json:"apps"`
		}{results})
	case observe:
		var w desktop.Window
		if err := json.Unmarshal(call.Arguments, &w); err != nil {
			return "", err
		}
		c, err := h.authorize(ctx, w.App, false)
		if err != nil {
			return "", err
		}
		o, err := c.Observe(ctx, w, h.Put)
		if err != nil {
			return "", err
		}
		h.Attach(call.ID, o.Image)
		return encode(struct {
			Tree  desktop.AXNode `json:"tree"`
			Image images.Ref     `json:"image"`
		}{o.Tree, o.Image})
	case Act:
		if _, isDrag, err := dragCall(call); err != nil || isDrag {
			return h.runDrag(ctx, call)
		}
		approved, ok := ctx.Value(targetKey{}).(desktop.Target)
		if !ok {
			return "", errors.New("computer action has not been assessed")
		}
		a, err := action(call)
		if err != nil {
			return "", err
		}
		c, err := h.authorize(ctx, a.App, true)
		if err != nil {
			return "", err
		}
		now, err := c.Resolve(ctx, a)
		if err != nil {
			return "", err
		}
		if provider.SubscriptionAccountOrigin(now.Origin) && tools.PaymentControl(now.Title+" "+now.Description) {
			return "", tools.ErrSubscriptionPurchase
		}
		if now != approved {
			return "", errors.New("approval_target_changed: the computer target changed; nothing ran")
		}
		if err = h.Turn.CheckAct(); err != nil {
			return "", err
		}
		result, err := c.Act(ctx, a)
		if err != nil {
			return "", err
		}
		return encode(result)
	}
	return "", tools.ErrArguments
}

func encode(v any) (string, error) { b, err := json.Marshal(v); return string(b), err }
