package service

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	p "github.com/bivlabs/biv/core/protocol"
)

type SubscriptionLimits struct {
	Engine        *core.Engine
	Store         *quota.SQLStore
	Subscriptions func() (map[string]string, <-chan struct{})
	Language      *Language
	Now           func() time.Time
	mu            sync.Mutex
	last          []p.QuotaWindow
	publish       func(p.QuotaResult) error
}

type quotaWake struct {
	store, accounts, language <-chan struct{}
	until                     time.Time
}

func (l *SubscriptionLimits) Read(ctx context.Context, who control.Principal, _ p.Empty) (p.QuotaResult, error) {
	if err := require(who, "read"); err != nil {
		return p.QuotaResult{}, err
	}
	bindings, _ := l.Subscriptions()
	for _, name := range modelroster.Providers {
		if _, ok := bindings[name]; ok {
			_, _ = l.Engine.QueryQuota(ctx, core.QuotaQuery{Provider: provider.Name(name), Auth: provider.OAuth})
		}
	}
	if err := ctx.Err(); err != nil {
		return p.QuotaResult{}, err
	}
	out, _, err := l.refresh(ctx)
	return out, err
}

func (l *SubscriptionLimits) Observe(ctx context.Context, publish func(p.QuotaResult) error) (func(), error) {
	l.publish = publish
	_, wake, err := l.refresh(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			var timer *time.Timer
			var tick <-chan time.Time
			if !wake.until.IsZero() {
				timer = time.NewTimer(wake.until.Sub(l.Now()))
				tick = timer.C
			}
			select {
			case <-ctx.Done():
			case <-wake.store:
			case <-wake.accounts:
			case <-wake.language:
			case <-tick:
			}
			if timer != nil {
				timer.Stop()
			}
			if ctx.Err() == nil {
				_, wake, _ = l.refresh(ctx)
			}
		}
	}()
	return func() { cancel(); <-done }, nil
}

func (l *SubscriptionLimits) refresh(ctx context.Context) (p.QuotaResult, quotaWake, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	bindings, changed := l.Subscriptions()
	wake := quotaWake{store: l.Store.Changed(), accounts: changed}
	out := p.QuotaResult{Windows: []p.QuotaWindow{}}
	var lang present.Lang
	if v := l.Language; v != nil {
		v.mu.Lock()
		wake.language = v.changed
		value, err := v.currentLocked(ctx)
		v.mu.Unlock()
		if err != nil {
			return out, wake, err
		}
		lang = present.Lang(value)
	}
	statuses, err := l.Store.List()
	if err != nil && !errors.Is(err, quota.ErrUnreadable) {
		return out, wake, err
	}
	now := l.Now()
	for _, s := range statuses {
		binding, ok := bindings[s.Provider]
		expiry := s.ObservedAt.Add(quota.FreshFor)
		if !ok || binding != s.BindingID || s.Auth != string(provider.OAuth) || s.ObservedAt.After(now) || !expiry.After(now) {
			continue
		}
		for _, w := range s.Windows {
			end := expiry
			if w.ResetAt != nil && w.ResetAt.Before(end) {
				end = *w.ResetAt
			}
			if !end.After(now) {
				continue
			}
			if wake.until.IsZero() || end.Before(wake.until) {
				wake.until = end
			}
			window := p.QuotaWindow{Provider: s.Provider, Window: w.Name, UsedPercent: w.UsedPercent, ResetsAt: w.ResetAt}
			out.Windows = append(out.Windows, present.SubscriptionWindow(lang, now.Location(), window, w.Minutes))
		}
	}
	slices.SortFunc(out.Windows, func(a, b p.QuotaWindow) int {
		if a.Provider != b.Provider {
			return strings.Compare(a.Provider, b.Provider)
		}
		return strings.Compare(a.Window, b.Window)
	})
	if (len(l.last) != 0 || len(out.Windows) != 0) && !reflect.DeepEqual(l.last, out.Windows) {
		if err := l.publish(out); err != nil {
			return out, wake, err
		}
	}
	l.last = out.Windows
	return out, wake, nil
}
