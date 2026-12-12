package service

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/bivlabs/biv/core/internal/modelroster"
)

type PicturesLocal struct {
	mu      sync.Mutex
	store   *modelroster.SQLStore
	on      atomic.Bool
	changed func(bool) error
}

func OpenPicturesLocal(ctx context.Context, store *modelroster.SQLStore) (*PicturesLocal, error) {
	on, err := store.PicturesLocal(ctx)
	if err != nil {
		return nil, err
	}
	l := &PicturesLocal{store: store}
	l.on.Store(on)
	return l, nil
}

func (l *PicturesLocal) On() bool { return l.on.Load() }

func (l *PicturesLocal) OnChanged(publish func(bool) error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.changed = publish
}

func (l *PicturesLocal) Set(ctx context.Context, local bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.on.Load() == local {
		return nil
	}
	if err := l.store.SetPicturesLocal(ctx, local); err != nil {
		return err
	}
	l.on.Store(local)
	if l.changed == nil {
		return nil
	}
	return l.changed(local)
}
