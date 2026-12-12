package modelroster

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
)

func (s *SQLStore) Language(ctx context.Context) (string, error) {
	return readState(ctx, s.db, func(ctx context.Context, tx *sql.Tx) (string, error) {
		var lang string
		err := tx.QueryRowContext(ctx, `SELECT language FROM user_language WHERE id=1`).Scan(&lang)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return lang, err
	})
}

func (s *SQLStore) SetLanguage(ctx context.Context, language string) error {
	_, err := s.SetLanguageOnce(ctx, language, "")
	return err
}

var ErrLanguageConflict = errors.New("language request key already used")

func (s *SQLStore) SetLanguageOnce(ctx context.Context, language, key string) (bool, error) {
	applied := false
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		if key != "" {
			var prior string
			err := tx.QueryRowContext(ctx, `SELECT language FROM language_request WHERE request_key=?`, key).Scan(&prior)
			switch {
			case err == nil && prior != language:
				return ErrLanguageConflict
			case err == nil:
				return nil
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO language_request VALUES(?,?)`, key, language); err != nil {
				return err
			}
		}
		applied = true
		_, err := tx.ExecContext(ctx, `INSERT INTO user_language VALUES(1,?) ON CONFLICT(id) DO UPDATE SET language=excluded.language`, language)
		return err
	})
	return applied && err == nil, err
}

func (s *SQLStore) PicturesLocal(ctx context.Context) (bool, error) {
	return readState(ctx, s.db, func(ctx context.Context, tx *sql.Tx) (bool, error) {
		var local bool
		err := tx.QueryRowContext(ctx, `SELECT keep_local FROM user_picture_setting WHERE id=1`).Scan(&local)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return local, err
	})
}

func (s *SQLStore) SetPicturesLocal(ctx context.Context, local bool) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO user_picture_setting VALUES(1,?) ON CONFLICT(id) DO UPDATE SET keep_local=excluded.keep_local`, local)
		return err
	})
}

func (s *SQLStore) SeedLanguage(ctx context.Context, language string) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO user_language VALUES(1,?) ON CONFLICT(id) DO NOTHING`, language)
		return err
	})
}

func loadDefault(ctx context.Context, tx *sql.Tx) (*Default, error) {
	var pin Default
	err := tx.QueryRowContext(ctx, `SELECT provider, auth, model, effort FROM roster_default WHERE id=1`).
		Scan(&pin.Provider, &pin.Auth, &pin.Model, &pin.Effort)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	pin, err = NormalizeDefault(pin)
	return &pin, err
}

func (s *SQLStore) Default() (*Default, error) {
	return readState(context.Background(), s.db, loadDefault)
}

func (s *SQLStore) SetDefault(ctx context.Context, value *Default) (*Default, error) {
	if value != nil {
		pin, err := NormalizeDefault(*value)
		if err != nil {
			return nil, err
		}
		value = &pin
	}
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		current, err := loadDefault(ctx, tx)
		if err != nil {
			return errors.Join(ErrConfiguration, err)
		}
		if reflect.DeepEqual(current, value) {
			return nil
		}
		if value == nil {
			_, err := tx.ExecContext(ctx, `DELETE FROM roster_default`)
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO roster_default(id, provider, auth, model, effort)
			VALUES (1,?,?,?,?)`, value.Provider, value.Auth, value.Model, value.Effort)
		return err
	})
	if err != nil {
		return nil, err
	}
	return value, nil
}

func loadSlots(ctx context.Context, tx *sql.Tx) ([]Slot, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name, provider, auth, model, effort,
		fallback_provider, fallback_auth, fallback_model, fallback_effort,
		switch_at, stop_at FROM roster_slot ORDER BY position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var slots []Slot
	for rows.Next() {
		var slot Slot
		p := &slot.Primary
		var f Choice
		if err := rows.Scan(&slot.Name, &p.Provider, &p.Auth, &p.Model, &p.Effort,
			&f.Provider, &f.Auth, &f.Model, &f.Effort, &slot.SwitchAt, &slot.StopAt); err != nil {
			return nil, err
		}
		if f != (Choice{}) {
			slot.Fallback = &f
		}
		slots = append(slots, slot)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return NormalizeSlots(slots)
}

func (s *SQLStore) Slots() ([]Slot, error) {
	return readState(context.Background(), s.db, loadSlots)
}

func (s *SQLStore) Slot(name string) (Slot, bool, error) {
	slots, err := s.Slots()
	for _, slot := range slots {
		if slot.Name == name {
			return slot, true, nil
		}
	}
	return Slot{}, false, err
}

func (s *SQLStore) SetSlots(ctx context.Context, input []Slot) ([]Slot, error) {
	slots, err := NormalizeSlots(input)
	if err != nil {
		return nil, err
	}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		current, err := loadSlots(ctx, tx)
		if err != nil {
			return errors.Join(ErrConfiguration, err)
		}
		if reflect.DeepEqual(current, slots) {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM roster_slot`); err != nil {
			return err
		}
		return insertSlots(ctx, tx, slots)
	})
	if err != nil {
		return nil, err
	}
	return slots, nil
}

func insertSlots(ctx context.Context, tx *sql.Tx, slots []Slot) error {
	for pos, v := range slots {
		var f Choice
		if v.Fallback != nil {
			f = *v.Fallback
		}
		p := v.Primary
		if _, err := tx.ExecContext(ctx, `INSERT INTO roster_slot(position, name, provider, auth, model, effort,
				fallback_provider, fallback_auth, fallback_model, fallback_effort, switch_at, stop_at)
				VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, pos, v.Name, p.Provider, p.Auth, p.Model, p.Effort,
			f.Provider, f.Auth, f.Model, f.Effort, v.SwitchAt, v.StopAt); err != nil {
			return err
		}
	}
	return nil
}
