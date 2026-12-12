package routes

import (
	"context"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
)

type SubscriptionPin struct {
	Provider  provider.Name
	Auth      provider.AuthMode
	BindingID string
}

func (r *Owner) Preflight(ctx context.Context, pin SubscriptionPin, manager *access.Manager, run claudecode.StatusRunner) access.SignInState {
	if pin.Auth != provider.OAuth || ctx.Err() != nil {
		return access.SignInTransient
	}
	backend, err := r.Backend(ctx, pin.Provider, pin.Auth)
	if err != nil || backend == nil {
		return access.SignInTransient
	}
	switch pin.Provider {
	case provider.OpenAI:
		if _, delegated := backend.(provider.OwnLogin); manager != nil && !delegated {
			return manager.SubscriptionStatus(ctx, pin.BindingID)
		}
	case provider.Anthropic:
		if c, ok := backend.(interface {
			SubscriptionStatus(context.Context, string, claudecode.StatusRunner) access.SignInState
		}); ok {
			return c.SubscriptionStatus(ctx, pin.BindingID, run)
		}
	}
	return access.SignInTransient
}
