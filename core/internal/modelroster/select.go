package modelroster

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
)

type Selection struct {
	Document Document
	Default  *Default
	Slots    []Slot
}

func selection(ctx context.Context, tx *sql.Tx) (v Selection, err error) {
	if v.Document, err = loadRoster(ctx, tx); err == nil {
		if v.Default, err = loadDefault(ctx, tx); err == nil {
			v.Slots, err = loadSlots(ctx, tx)
		}
	}
	return v, err
}

func (s *SQLStore) Selection(ctx context.Context) (Selection, error) {
	return readState(ctx, s.db, selection)
}

var ErrSelectionConflict = errors.New("model selection request key was reused")

func (s *SQLStore) SelectSlot(ctx context.Context, caller, key, digest, name string, selected Choice) (Selection, error) {
	var out Selection
	err := s.db.Write(ctx, func(tx *sql.Tx) (err error) {
		out, err = selectSlotTx(ctx, tx, caller, key, digest, name, selected)
		return err
	})
	return out, err
}

func selectSlotTx(ctx context.Context, tx *sql.Tx, caller, key, digest, name string, selected Choice) (out Selection, err error) {
	var stored string
	var result []byte
	err = tx.QueryRowContext(ctx, `SELECT digest,result FROM roster_selection_receipt WHERE caller=? AND request_key=?`, caller, key).Scan(&stored, &result)
	if err == nil {
		if stored != digest {
			return out, ErrSelectionConflict
		}
		return out, json.Unmarshal(result, &out)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	if out, err = selection(ctx, tx); err != nil {
		return out, err
	}
	if !slices.Contains(chooseOffered(out, selected.Provider), selected.Model) {
		return out, ErrInvalidSlots
	}
	choice, err := normalizeChoice(selected)
	if err != nil {
		return out, err
	}
	if name == "default" && out.Default != nil {
		_, err = tx.ExecContext(ctx, `UPDATE roster_default SET provider=?,auth=?,model=?,effort=? WHERE id=1`, choice.Provider, choice.Auth, choice.Model, choice.Effort)
		out.Default = new(Default(choice))
	} else {
		out.Slots, err = selectPrimary(ctx, tx, out.Slots, name, choice)
	}
	if err != nil {
		return out, err
	}
	if result, err = json.Marshal(out); err != nil {
		return out, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO roster_selection_receipt VALUES(?,?,?,?)`, caller, key, digest, result)
	return out, err
}

func selectPrimary(ctx context.Context, tx *sql.Tx, slots []Slot, name string, choice Choice) ([]Slot, error) {
	idx := slices.IndexFunc(slots, func(v Slot) bool { return v.Name == name })
	if idx < 0 {
		slots = append(slots, Slot{Name: name, Primary: choice})
	} else {
		slot := &slots[idx]
		if slot.Fallback != nil && slot.Fallback.Provider == choice.Provider {
			slot.Fallback = new(slot.Primary)
		}
		slot.Primary = choice
	}
	slots, err := NormalizeSlots(slots)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM roster_slot`); err != nil {
		return nil, err
	}
	return slots, insertSlots(ctx, tx, slots)
}
