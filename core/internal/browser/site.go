package browser

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strings"

	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/desktop/consent"
	"github.com/bivlabs/biv/core/internal/desktop/screen"
	"github.com/bivlabs/biv/core/internal/provider"
)

func siteOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if port := u.Port(); port != "" && port != "443" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return "https://" + host
}

type SiteAccess struct {
	Notice   screen.Sink
	Store    *consent.Store
	Question func(context.Context, provider.ToolCall) (string, error)
	CallID   string
}

func (s SiteAccess) allow(ctx context.Context, origin string) error {
	if origin == "" || s.Store == nil || s.Question == nil {
		return errors.New("site permission is unavailable")
	}
	r, err := s.Store.Get(ctx, consent.Subject{Kind: consent.Site, ID: origin})
	if err != nil {
		return err
	}
	if r.Decision == "" {
		spec := decisions.QuestionSpec{Title: "Website permission", Prompt: "Biv wants to click and type on " + origin + " for you. Allow?", Required: true,
			Options: []decisions.QuestionOption{{ID: "allow", Label: "Allow"}, {ID: "deny", Label: "Don't allow"}}}
		args, err := json.Marshal(spec)
		if err != nil {
			return err
		}
		raw, err := s.Question(screen.Question(ctx, "site_asked", origin), provider.ToolCall{ID: s.CallID, Name: "ask_user", Arguments: args})
		if err != nil {
			return err
		}
		var answer decisions.QuestionAnswer
		if json.Unmarshal([]byte(raw), &answer) != nil || answer.Skipped || answer.Text != "" || len(answer.Choices) != 1 {
			return errors.New("site permission was not granted")
		}
		decision := consent.Decision(answer.Choices[0])
		if err := s.Store.Set(ctx, r, decision); err != nil {
			return err
		}
		r.Decision = decision
		if err := s.Notice.Emit("site_answered", origin, string(decision)); err != nil {
			return err
		}
	}
	if r.Decision != consent.Allow {
		return errors.New("site permission was not granted")
	}
	return nil
}
