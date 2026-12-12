package extbind

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"

	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/trust"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

type resolved struct {
	*entry
	state trust.Decision
}

func (b *Binder) resolve(ctx context.Context, rows []*entry) ([]resolved, error) {
	states := map[*entry]trust.Decision{}
	result := make([]resolved, 0, len(rows))
	for _, e := range rows {
		r, _, err := b.trust.Get(ctx, e.subject, e.digest)
		if err != nil {
			return nil, err
		}
		d := r.Decision
		if e.prompt.PromptKind == "" && d == trust.Undecided {
			d = trust.Allowed
		}
		if e.parent != nil && states[e.parent] != trust.Allowed {
			d = states[e.parent]
		}
		states[e] = d
		result = append(result, resolved{e, d})
	}
	return result, nil
}

func (b *Binder) review(ctx context.Context, s extport.Scope, injectedHooks bool) ([]resolved, error) {
	rows, err := b.inventory(ctx, s, injectedHooks)
	if err != nil {
		return nil, err
	}
	states := map[*entry]trust.Decision{}
	asked := false
	for _, e := range rows {
		if e.parent != nil && states[e.parent] != trust.Allowed {
			continue
		}
		state, question, err := b.consent(ctx, s, e, "")
		if err != nil {
			return nil, err
		}
		states[e] = state
		asked = asked || question
	}
	if asked {
		rows, err = b.inventory(ctx, s, injectedHooks)
		if err != nil {
			return nil, err
		}
	}
	result, err := b.resolve(ctx, rows)
	if err != nil {
		return nil, err
	}
	for _, r := range result {
		if err := b.syncSkills(ctx, s, r); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (b *Binder) consent(ctx context.Context, s extport.Scope, e *entry, callID string) (trust.Decision, bool, error) {
	get := func() (trust.Record, trust.Fingerprint, error) { return b.trust.Get(ctx, e.subject, e.digest) }
	r, _, err := get()
	if err != nil {
		return r.Decision, false, err
	}
	if r.Decision != trust.Undecided {
		if r.Decision == trust.Declined && e.prompt.PromptKind == "project" {
			n := e.prompt
			n.Event = "project_off"
			return r.Decision, false, s.Notice(n, "")
		}
		return r.Decision, false, nil
	}
	if e.prompt.PromptKind == "" {
		return trust.Allowed, false, nil
	}
	n := e.prompt
	if n.PromptKind == "project" {
		n.Event = "project_off"
		if err := s.Notice(n, ""); err != nil {
			return "", false, err
		}
	}
	if s.Unattended {
		n.Event = "unattended_off"
		return trust.Undecided, false, announce(s, n)
	}
	release, err := b.acquire(ctx, "trust\x00"+string(e.subject.Kind)+"\x00"+string(e.subject.Origin)+"\x00"+e.subject.ID)
	if err != nil {
		return "", false, err
	}
	defer release()
	r, previous, err := get()
	if err != nil || r.Decision != trust.Undecided {
		return r.Decision, true, err
	}
	spec := present.TrustQuestion(present.Lang(s.Language), n)
	args, err := json.Marshal(spec)
	if err != nil {
		return "", false, err
	}
	if s.Question == nil {
		return "", false, errors.New("extension trust question is unavailable")
	}
	if callID == "" {
		callID = "trust-" + rand.Text()
	}
	n.Event, n.CallID = "trust_asked", callID
	if err := announce(s, n); err != nil {
		return "", false, err
	}
	raw, err := s.Question(extport.WithTrustQuestion(ctx, n), provider.ToolCall{ID: callID, Name: "ask_user", Arguments: args})
	if err != nil {
		return "", true, err
	}
	var a decisions.QuestionAnswer
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return "", true, err
	}
	n.Event = "trust_answered"
	if err := announce(s, n); err != nil {
		return "", true, err
	}
	if a.Skipped || a.Text != "" || len(a.Choices) != 1 {
		return trust.Undecided, true, nil
	}
	var d trust.Decision
	switch a.Choices[0] {
	case "allow":
		d = trust.Allowed
	case "decline":
		d = trust.Declined
	default:
		return trust.Undecided, true, nil
	}
	err = b.trust.Decide(ctx, e.subject, previous, e.digest, d)
	if errors.Is(err, trust.ErrConflict) {
		r, _, err = get()
		return r.Decision, true, err
	}
	return d, true, err
}

func announce(s extport.Scope, n protocol.ExtensionNotice) error {
	return s.Notice(n, present.ExtensionText(n))
}
