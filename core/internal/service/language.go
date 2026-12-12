package service

import (
	"context"
	"errors"
	"sync"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	p "github.com/bivlabs/biv/core/protocol"
)

type Language struct {
	mu              sync.Mutex
	store           *modelroster.SQLStore
	active, pending string
	changed         chan struct{}
	applied         func(string)
}

func OpenLanguage(ctx context.Context, store *modelroster.SQLStore) (*Language, error) {
	active, err := store.Language(ctx)
	if err != nil {
		return nil, err
	}
	return &Language{store: store, active: active, changed: make(chan struct{})}, nil
}

func (l *Language) currentLocked(ctx context.Context) (string, error) {
	if l.active == "" && l.pending == "" {
		value, err := l.store.Language(ctx)
		if err != nil {
			return "", err
		}
		l.active = value
	}
	return l.active, nil
}

func (l *Language) Current(ctx context.Context) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.currentLocked(ctx)
}

func (l *Language) OnApplied(enqueue func(string)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.applied = enqueue
}

type languageRequestKey struct{}

func (l *Language) Set(ctx context.Context, value string) error {
	if value != "ko" && value != "en" {
		return core.ErrInvalid
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, err := l.currentLocked(ctx); err != nil {
		return err
	}
	key, _ := ctx.Value(languageRequestKey{}).(string)
	applied, err := l.store.SetLanguageOnce(ctx, value, key)
	if errors.Is(err, modelroster.ErrLanguageConflict) {
		return core.ErrConflict
	}
	if err != nil || !applied {
		return err
	}
	l.pending = value
	return nil
}

func (s *Threads) SetLanguage(ctx context.Context, who control.Principal, q p.SettingsLanguageParams) (p.Empty, error) {
	var out p.Empty
	if err := require(who, "submit"); err != nil {
		return out, err
	}
	m, unlock, err := s.mutation(who, "settings/language", q.RequestKey, q)
	if err != nil {
		return out, err
	}
	defer unlock()
	ctx = context.WithValue(ctx, languageRequestKey{}, m.Key)
	return out, who.Commit(ctx, func() error { return s.Language.Set(ctx, q.Language) })
}

func (l *Language) Admit(ctx context.Context, record func(string) error) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	value, err := l.currentLocked(ctx)
	if err != nil {
		return err
	}
	if l.pending != "" {
		value = l.pending
	}
	pinned := value
	if pinned == "" {
		pinned = string(present.English)
	}
	if err := record(pinned); err != nil {
		return err
	}
	if value != l.active {
		close(l.changed)
		l.changed = make(chan struct{})
		if l.applied != nil && l.pending != "" {
			l.applied(value)
		}
	}
	l.active, l.pending = value, ""
	return nil
}
