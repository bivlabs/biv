package modelroster

import (
	"context"
	"database/sql"
	"errors"
)

func (s *SQLStore) ConversationRoute(thread string) (*Choice, error) {
	return readState(context.Background(), s.db, func(ctx context.Context, tx *sql.Tx) (*Choice, error) {
		return loadConversationRoute(ctx, tx, thread)
	})
}

func loadConversationRoute(ctx context.Context, tx *sql.Tx, thread string) (*Choice, error) {
	var c Choice
	err := tx.QueryRowContext(ctx, `SELECT provider, auth, model, effort FROM conversation_route WHERE thread=?`, thread).
		Scan(&c.Provider, &c.Auth, &c.Model, &c.Effort)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c, err = normalizeChoice(c)
	return &c, err
}

func clearConversationRoute(ctx context.Context, tx *sql.Tx, thread string) (bool, error) {
	res, err := tx.ExecContext(ctx, `DELETE FROM conversation_route WHERE thread=?`, thread)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func setConversationRoute(ctx context.Context, tx *sql.Tx, thread string, choice Choice) error {
	choice, err := normalizeChoice(choice)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO conversation_route(thread, provider, auth, model, effort) VALUES (?,?,?,?,?)
		ON CONFLICT(thread) DO UPDATE SET provider=excluded.provider, auth=excluded.auth, model=excluded.model, effort=excluded.effort`,
		thread, choice.Provider, choice.Auth, choice.Model, choice.Effort)
	return err
}
