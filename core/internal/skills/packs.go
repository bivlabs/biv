package skills

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

const MaxPackRoots = 4

func (c Catalog) PackRoots() ([]string, error) {
	state, err := c.storage().configuration()
	if err != nil {
		return nil, err
	}
	return append([]string{}, state.Packs...), nil
}

func (c Catalog) AddPackRoot(ctx context.Context, path string) ([]string, error) {
	if !absolute(path) {
		return nil, fmt.Errorf("%w: a pack root is an absolute clean path", ErrInvalid)
	}
	var packs []string
	err := c.storage().update(ctx, func(state *configuration) (bool, error) {
		packs = state.Packs
		if slices.Contains(state.Packs, path) {
			return false, nil
		}
		if len(state.Packs) >= MaxPackRoots {
			return false, fmt.Errorf("%w: at most %d pack roots", ErrConflict, MaxPackRoots)
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || resolved != path {
			return false, errors.Join(fmt.Errorf("%w: a pack root must be an existing canonical directory", ErrInvalid), err)
		}
		root, err := os.OpenRoot(path)
		if err != nil {
			return false, errors.Join(ErrInvalid, err)
		}
		if err := root.Close(); err != nil {
			return false, err
		}
		state.Packs = append(state.Packs, path)
		packs = state.Packs
		return true, nil
	})
	return append([]string{}, packs...), err
}

func (c Catalog) RemovePackRoot(ctx context.Context, path string) ([]string, error) {
	var packs []string
	err := c.storage().update(ctx, func(state *configuration) (bool, error) {
		index := slices.Index(state.Packs, path)
		if index < 0 {
			return false, fmt.Errorf("%w: pack root %s", ErrNotFound, path)
		}
		state.Packs = slices.Delete(state.Packs, index, index+1)
		if len(state.Packs) == 0 {
			state.Packs = nil
		}
		packs = state.Packs
		return true, nil
	})
	return append([]string{}, packs...), err
}
