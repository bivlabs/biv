package modelroster

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
)

var ErrChoiceConflict = errors.New("model choice request key was reused")

type Ask struct {
	Profile string `json:"profile,omitempty"`
	Model   string `json:"model,omitempty"`
	Plan    string `json:"plan,omitempty"`
	Effort  string `json:"effort,omitempty"`
	Switch  string `json:"switch,omitempty"`
	Scope   string `json:"scope"`
}

type ChoiceInput struct {
	Ask        Ask
	Key        string
	Thread     string
	Current    Choice
	Slot       string
	Unattended bool
	ClaudeOn   bool
	Catalog    func(context.Context) (map[string]json.RawMessage, bool)
	Efforts    func(ctx context.Context, provider, model string) ([]string, bool)
	ClaudeOpen func(ctx context.Context, route Choice, stopAt int) (string, error)
}

type ChoiceResult struct {
	Result     string      `json:"result"`
	Provider   string      `json:"provider,omitempty"`
	Model      string      `json:"model,omitempty"`
	Effort     string      `json:"effort,omitempty"`
	Switch     string      `json:"switch,omitempty"`
	Scope      string      `json:"scope"`
	Applies    string      `json:"applies"`
	Facts      *Facts      `json:"facts,omitempty"`
	Reason     string      `json:"reason,omitempty"`
	Candidates []Candidate `json:"candidates,omitempty"`
	Efforts    []string    `json:"efforts,omitempty"`
}

func (s *SQLStore) Choose(ctx context.Context, in ChoiceInput) (ChoiceResult, error) {
	raw, err := json.Marshal(struct {
		Ask    Ask    `json:"ask"`
		Thread string `json:"thread"`
	}{in.Ask, in.Thread})
	if err != nil {
		return ChoiceResult{}, err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	prior, err := readState(ctx, s.db, func(ctx context.Context, tx *sql.Tx) (choiceReceipt, error) {
		return loadChoiceReceipt(ctx, tx, in.Key, digest)
	})
	if err != nil || prior.ok {
		return prior.result, err
	}
	var out ChoiceResult
	var chosen Choice
	var refused bool
	apply := chooseApply
	switch {
	case in.Ask.Switch != "":
		apply = switchApply
		out = ChoiceResult{Result: "changed", Switch: in.Ask.Switch, Scope: in.Ask.Scope, Applies: "next_turn"}
	case in.Ask.Effort != "":
		apply = effortApply
		if out, refused, err = effortPick(ctx, s, in); err != nil {
			return ChoiceResult{}, err
		}
	default:
		sel, err := s.Selection(ctx)
		if err != nil {
			return ChoiceResult{}, err
		}
		if out, chosen, refused, err = choosePick(ctx, in, sel); err != nil {
			return ChoiceResult{}, err
		}
		if in.Ask.Profile == "default" {
			apply = chooseWithdraw
		}
	}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		if prior, err := loadChoiceReceipt(ctx, tx, in.Key, digest); err != nil || prior.ok {
			out = prior.result
			return err
		}
		if !refused {
			if err := apply(ctx, tx, in, digest, chosen, &out); err != nil {
				return err
			}
		}
		result, err := json.Marshal(out)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO model_choice_receipt VALUES(?,?,?)`, in.Key, digest, result)
		return err
	})
	return out, err
}

type choiceReceipt struct {
	ok     bool
	result ChoiceResult
}

func loadChoiceReceipt(ctx context.Context, tx *sql.Tx, key, digest string) (choiceReceipt, error) {
	var stored string
	var result []byte
	err := tx.QueryRowContext(ctx, `SELECT digest, result FROM model_choice_receipt WHERE request_key=?`, key).Scan(&stored, &result)
	if errors.Is(err, sql.ErrNoRows) {
		return choiceReceipt{}, nil
	}
	if err != nil {
		return choiceReceipt{}, err
	}
	if stored != digest {
		return choiceReceipt{}, ErrChoiceConflict
	}
	var r choiceReceipt
	r.ok = true
	return r, json.Unmarshal(result, &r.result)
}

func choosePick(ctx context.Context, in ChoiceInput, sel Selection) (ChoiceResult, Choice, bool, error) {
	out := ChoiceResult{Scope: in.Ask.Scope, Applies: "next_turn"}
	refuse := func(reason string, candidates []Candidate) (ChoiceResult, Choice, bool, error) {
		out.Result, out.Reason, out.Candidates = "refused", reason, candidates
		return out, Choice{}, true, nil
	}
	records, read := map[string]json.RawMessage(nil), false
	if in.Catalog != nil {
		records, read = in.Catalog(ctx)
	}
	facts := func(name, model string) Facts {
		if name != "openai" {
			return Capabilities(name, model, nil)
		}
		return Capabilities(name, model, records[model])
	}
	var offered, candidates []Candidate
	for _, name := range Providers {
		for _, model := range chooseOffered(sel, name) {
			if _, listed := records[model]; name == "openai" && read && !listed {
				continue
			}
			c := Candidate{Provider: name, Model: model, Facts: facts(name, model)}
			offered = append(offered, c)
			if name != "anthropic" || in.ClaudeOn {
				candidates = append(candidates, c)
			}
		}
	}
	listed := candidates
	if len(listed) > MaxModels {
		listed = listed[:MaxModels]
	}
	usable := func(c Candidate) bool { return !in.Unattended || c.Provider == "openai" }
	var found Candidate
	var route Choice
	switch {
	case in.Ask.Profile == "default":
		var ok bool
		if route, ok = newConversationRoute(sel, "default", "work"); !ok {
			return refuse("no_known_model", listed)
		}
		found = Candidate{Provider: route.Provider, Model: route.Model, Facts: facts(route.Provider, route.Model)}
	case in.Ask.Plan != "":
		provider := choosePlanProvider(in.Ask.Plan, in.Current.Provider)
		var ok bool
		if provider == in.Current.Provider && in.Current.Auth == "oauth" {
			route, ok = in.Current, true
		} else if route, ok = choosePlanRoute(sel, in.Slot, provider, offered); !ok {
			return refuse("not_on_routes", listed)
		}
		found = Candidate{Provider: route.Provider, Model: route.Model, Facts: facts(route.Provider, route.Model)}
	case in.Ask.Profile != "":
		var choices []Candidate
		for _, c := range candidates {
			if usable(c) {
				choices = append(choices, c)
			}
		}
		var ok bool
		if found, ok = chooseProfile(in.Ask.Profile, in.Current.Provider, choices); !ok {
			if _, elsewhere := chooseProfile(in.Ask.Profile, in.Current.Provider, candidates); elsewhere {
				return refuse("unavailable_here", nil)
			}
			return refuse("no_known_model", listed)
		}
		route = Choice{Provider: found.Provider, Auth: "oauth", Model: found.Model}
	default:
		named := -1
		for i, c := range offered {
			if c.Model == in.Ask.Model && (named < 0 || c.Provider == in.Current.Provider) {
				named = i
			}
		}
		if named < 0 {
			if in.Current.Auth != "oauth" && in.Current.Model == in.Ask.Model {
				return refuse("api_key_route", nil)
			}
			return refuse("not_on_routes", listed)
		}
		found = offered[named]
		route = Choice{Provider: found.Provider, Auth: "oauth", Model: found.Model}
	}
	if !usable(found) {
		return refuse("unavailable_here", nil)
	}
	if found.Provider == "anthropic" && !chooseSameModel(in.Current, route) {
		reason := ""
		if !in.ClaudeOn {
			reason = ChoiceSignInNeeded
		} else if in.ClaudeOpen != nil {
			var err error
			if reason, err = in.ClaudeOpen(ctx, route, chooseStopAt(sel, in.Slot, route)); err != nil {
				return ChoiceResult{}, Choice{}, false, err
			}
		}
		if reason != "" {
			out.Provider = found.Provider
			return refuse(reason, nil)
		}
	}
	out.Result, out.Provider, out.Model, out.Facts = "changed", found.Provider, found.Model, &found.Facts
	return out, route, false, nil
}

func newConversationRoute(sel Selection, slots ...string) (Choice, bool) {
	if sel.Default != nil {
		return Choice(*sel.Default), true
	}
	for _, name := range slots {
		for _, slot := range sel.Slots {
			if slot.Name == name {
				return slot.Primary, true
			}
		}
	}
	return Choice{}, false
}

func chooseApply(ctx context.Context, tx *sql.Tx, in ChoiceInput, digest string, chosen Choice, out *ChoiceResult) error {
	row, err := loadConversationRoute(ctx, tx, in.Thread)
	if err != nil {
		return err
	}
	conversation := in.Current
	if row != nil {
		conversation = *row
	}
	changed, err := choosePinDefault(ctx, tx, in, digest, chosen)
	if err != nil {
		return err
	}
	if !chooseSameModel(conversation, chosen) {
		if err := setConversationRoute(ctx, tx, in.Thread, chosen); err != nil {
			return err
		}
		changed = true
	}
	if !changed {
		out.Result = "unchanged"
	}
	return nil
}

func chooseWithdraw(ctx context.Context, tx *sql.Tx, in ChoiceInput, digest string, chosen Choice, out *ChoiceResult) error {
	pinned, err := choosePinDefault(ctx, tx, in, digest, chosen)
	if err != nil {
		return err
	}
	cleared, err := clearConversationRoute(ctx, tx, in.Thread)
	if err != nil {
		return err
	}
	if !pinned && !cleared {
		out.Result = "unchanged"
	}
	return nil
}

func choosePinDefault(ctx context.Context, tx *sql.Tx, in ChoiceInput, digest string, chosen Choice) (bool, error) {
	if in.Ask.Scope != "always" {
		return false, nil
	}
	sel, err := selection(ctx, tx)
	if err != nil {
		return false, err
	}
	if current, ok := newConversationRoute(sel, "default"); ok && chooseSameModel(current, chosen) {
		return false, nil
	}
	_, err = selectSlotTx(ctx, tx, "model_choice", in.Key, digest, "default", chosen)
	return err == nil, err
}

func chooseSameModel(a, b Choice) bool {
	return a.Provider == b.Provider && a.Auth == b.Auth && a.Model == b.Model
}
