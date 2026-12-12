package modelroster

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
)

const (
	EffortHighest = "highest"
	EffortLowest  = "lowest"
	EffortDefault = "default"
)

var effortRank = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

func ValidEffort(word string) bool {
	return word != "" && len(word) <= maxEffortBytes && !strings.ContainsFunc(word, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_'
	})
}

func ResolveEffort(intent, base string, offered []string, known bool) string {
	if !known || intent == "" || intent == EffortDefault {
		return base
	}
	if intent != EffortHighest && intent != EffortLowest {
		if slices.Contains(offered, intent) {
			return intent
		}
		return base
	}
	best := -1
	for _, effort := range offered {
		if rank := slices.Index(effortRank, effort); rank >= 0 && (best < 0 || (intent == EffortHighest) == (rank > best)) {
			best = rank
		}
	}
	if best < 0 {
		return base
	}
	return effortRank[best]
}

func (s *SQLStore) EffortIntent(thread string) (string, error) {
	return readState(context.Background(), s.db, func(ctx context.Context, tx *sql.Tx) (string, error) {
		conversation, always, err := loadEffortIntents(ctx, tx, thread)
		return effectiveEffort(conversation, always), err
	})
}

func loadEffortIntents(ctx context.Context, tx *sql.Tx, thread string) (conversation, always string, err error) {
	err = tx.QueryRowContext(ctx, `SELECT intent FROM conversation_effort WHERE thread=?`, thread).Scan(&conversation)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if err != nil {
		return "", "", err
	}
	err = tx.QueryRowContext(ctx, `SELECT intent FROM default_effort WHERE id=1`).Scan(&always)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return conversation, always, err
}

func effectiveEffort(conversation, always string) string {
	if conversation == "" {
		conversation = always
	}
	if conversation == EffortDefault {
		return ""
	}
	return conversation
}

func effortPick(ctx context.Context, s *SQLStore, in ChoiceInput) (ChoiceResult, bool, error) {
	out := ChoiceResult{Result: "changed", Scope: in.Ask.Scope, Applies: "next_turn"}
	row, err := readState(ctx, s.db, func(ctx context.Context, tx *sql.Tx) (*Choice, error) {
		return loadConversationRoute(ctx, tx, in.Thread)
	})
	if err != nil {
		return out, false, err
	}
	working := in.Current
	if row != nil {
		working = *row
	}
	out.Provider, out.Model = working.Provider, working.Model
	refuse := func(reason string, efforts []string) (ChoiceResult, bool, error) {
		out.Result, out.Reason, out.Efforts = "refused", reason, efforts
		return out, true, nil
	}
	if working.Auth != "oauth" {
		return refuse("api_key_route", nil)
	}
	if in.Ask.Effort == EffortDefault {
		return out, false, nil
	}
	var offered []string
	known := false
	if in.Efforts != nil {
		offered, known = in.Efforts(ctx, working.Provider, working.Model)
	}
	if !known {
		return refuse("efforts_unknown", nil)
	}
	if out.Effort = ResolveEffort(in.Ask.Effort, "", offered, true); out.Effort == "" {
		return refuse("effort_not_offered", offered)
	}
	return out, false, nil
}

func effortApply(ctx context.Context, tx *sql.Tx, in ChoiceInput, _ string, _ Choice, out *ChoiceResult) error {
	conversation, always, err := loadEffortIntents(ctx, tx, in.Thread)
	if err != nil {
		return err
	}
	nextConversation, nextAlways := in.Ask.Effort, always
	switch {
	case in.Ask.Scope == "always" && in.Ask.Effort == EffortDefault:
		nextConversation, nextAlways = "", ""
	case in.Ask.Scope == "always":
		nextAlways = in.Ask.Effort
	case in.Ask.Effort == EffortDefault && always == "":
		nextConversation = ""
	}
	if nextConversation != conversation {
		query, args := `DELETE FROM conversation_effort WHERE thread=?`, []any{in.Thread}
		if nextConversation != "" {
			query, args = `INSERT INTO conversation_effort(thread, intent) VALUES (?,?)
				ON CONFLICT(thread) DO UPDATE SET intent=excluded.intent`, append(args, nextConversation)
		}
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}
	}
	if nextAlways != always {
		query, args := `DELETE FROM default_effort`, []any(nil)
		if nextAlways != "" {
			query, args = `INSERT INTO default_effort(id, intent) VALUES (1,?)
				ON CONFLICT(id) DO UPDATE SET intent=excluded.intent`, []any{nextAlways}
		}
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}
	}
	if nextAlways == always && effectiveEffort(nextConversation, nextAlways) == effectiveEffort(conversation, always) {
		out.Result = "unchanged"
	}
	return nil
}
