package modelroster

import (
	"context"
	"database/sql"
	"errors"
)

const (
	SwitchAllow = "allow"
	SwitchStop  = "stop"
)

func (s *SQLStore) PlanSwitch(thread string) (bool, error) {
	return readState(context.Background(), s.db, func(ctx context.Context, tx *sql.Tx) (bool, error) {
		conversation, always, err := loadPlanSwitch(ctx, tx, thread)
		return planSwitchOn(conversation, always), err
	})
}

func loadPlanSwitch(ctx context.Context, tx *sql.Tx, thread string) (conversation, always *bool, err error) {
	read := func(query string, arg any) (*bool, error) {
		var allowed bool
		err := tx.QueryRowContext(ctx, query, arg).Scan(&allowed)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return &allowed, err
	}
	if conversation, err = read(`SELECT allowed FROM conversation_plan_switch WHERE thread=?`, thread); err != nil {
		return nil, nil, err
	}
	always, err = read(`SELECT allowed FROM default_plan_switch WHERE id=?`, 1)
	return conversation, always, err
}

func planSwitchOn(conversation, always *bool) bool {
	if conversation != nil {
		return *conversation
	}
	return always != nil && *always
}

func switchApply(ctx context.Context, tx *sql.Tx, in ChoiceInput, _ string, _ Choice, out *ChoiceResult) error {
	conversation, always, err := loadPlanSwitch(ctx, tx, in.Thread)
	if err != nil {
		return err
	}
	allowed := in.Ask.Switch == SwitchAllow
	before := planSwitchOn(conversation, always)
	if in.Ask.Scope == "always" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM conversation_plan_switch WHERE thread=?`, in.Thread); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO default_plan_switch(id, allowed) VALUES (1,?)
			ON CONFLICT(id) DO UPDATE SET allowed=excluded.allowed`, allowed); err != nil {
			return err
		}
	} else if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_plan_switch(thread, allowed) VALUES (?,?)
		ON CONFLICT(thread) DO UPDATE SET allowed=excluded.allowed`, in.Thread, allowed); err != nil {
		return err
	}
	if before == allowed && (in.Ask.Scope != "always" || always != nil && *always == allowed) {
		out.Result = "unchanged"
	}
	return nil
}
