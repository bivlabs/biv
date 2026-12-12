package core

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/agent/routes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

type credentialBindings interface {
	Acquire(context.Context, provider.Name, provider.AuthMode, string) (access.Snapshot, func(), error)
}

func validAuthBinding(id string) bool {
	return len(id) <= 128 && strings.Trim(id, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") == ""
}

func sameAdmissionRequest(recorded, submitted Request) bool {
	if submitted.ModelSlot != "" && submitted.ModelSlot == recorded.ModelSlot && submitted.ModelChoice == nil {
		submitted.Provider, submitted.Auth, submitted.Model = recorded.Provider, recorded.Auth, recorded.Model
		submitted.Reasoning, submitted.AllowRouteChange, submitted.ModelChoice = recorded.Reasoning, recorded.AllowRouteChange, recorded.ModelChoice
	}
	if submitted.EffortIntent != "" && submitted.EffortIntent == recorded.EffortIntent {
		submitted.Reasoning.Effort = recorded.Reasoning.Effort
	}
	if submitted.AuthBindingID == "" {
		recorded.AuthBindingID = ""
	}
	if recorded.ClientID == "" {
		submitted.ClientID, submitted.AgentClient = "", recorded.AgentClient
	}
	return reflect.DeepEqual(recorded, submitted)
}

func (e *Engine) inheritAuthBinding(request *Request, source Request) error {
	if source.AuthBindingID == "" {
		if _, binds := e.config.Credentials.(credentialBindings); binds {
			return fmt.Errorf("%w: historical session has no account binding; select an independent session", ErrConflict)
		}
	}
	if request.AuthBindingID != "" && request.AuthBindingID != source.AuthBindingID {
		return access.ErrBindingMismatch
	}
	request.AuthBindingID = source.AuthBindingID
	return nil
}

func (e *Engine) acquireAuth(ctx context.Context, request Request) (Request, func(), error) {
	if request.Unattended && request.Loop.Version == 1 && request.AuthBindingID != "" {
		manager, _ := e.config.Credentials.(*access.Manager)
		if err := checkSubscription(ctx, e.routes, manager, request); err != nil {
			return Request{}, nil, err
		}
		_, release, err := manager.Acquire(ctx, request.Provider, request.Auth, request.AuthBindingID)
		if err != nil {
			return Request{}, nil, &SignInRequiredError{access.SignInTransient}
		}
		return request, release, nil
	}
	own, ok, err := e.routes.OwnLogin(ctx, request.Provider, request.Auth)
	if err != nil {
		return Request{}, nil, err
	}
	if ok {
		binding, err := own.Login(ctx)
		if err != nil {
			return Request{}, nil, err
		}
		if request.AuthBindingID != "" && request.AuthBindingID != binding {
			return Request{}, nil, access.ErrBindingMismatch
		}
		request.AuthBindingID = binding
		return request, nil, nil
	}
	bindings, binds := e.config.Credentials.(credentialBindings)
	if !binds {
		if request.AuthBindingID != "" {
			return Request{}, nil, fmt.Errorf("%w: credential owner does not support account binding", ErrInvalid)
		}
		return request, nil, nil
	}
	binding, release, err := bindings.Acquire(ctx, request.Provider, request.Auth, request.AuthBindingID)
	if err != nil {
		return Request{}, nil, err
	}
	request.AuthBindingID = binding.BindingID
	return request, release, nil
}

type SignInRequiredError struct{ Reason access.SignInState }

func (e *SignInRequiredError) Error() string {
	return string(e.Outcome()) + ": " + string(e.Reason)
}
func (*SignInRequiredError) Outcome() protocol.RunOutcome { return protocol.RunSignInRequired }
func (*SignInRequiredError) Unwrap() error                { return provider.ErrCredentials }

func PinUnattendedSubscription(ctx context.Context, e *Engine, request *Request) error {
	slotName, stopAt := request.ModelSlot, 0
	if slotName != "" {
		slot, found, err := e.Roster.Slot(slotName)
		if err != nil {
			return err
		}
		if !found {
			return &SignInRequiredError{access.SignInAbsent}
		}
		c := slot.Primary
		stopAt = slot.StopAt
		request.Provider, request.Auth, request.Model = provider.Name(c.Provider), provider.AuthMode(c.Auth), c.Model
		request.Reasoning.Effort, request.ModelSlot = c.Effort, ""
	}
	manager, _ := e.config.Credentials.(*access.Manager)
	if request.AuthBindingID == "" && request.Provider == provider.OpenAI && request.Auth == provider.OAuth && manager != nil {
		s, err := manager.Inspect(ctx, request.Provider, request.Auth)
		if err != nil {
			return &SignInRequiredError{access.SignInTransient}
		}
		request.AuthBindingID = s.BindingID
	}
	if err := checkSubscription(ctx, e.routes, manager, *request); err != nil || slotName == "" {
		return err
	}
	statuses, err := e.Quota.Routing()
	if err != nil {
		return err
	}
	if stop := slotStop(statuses, e.now(), slotName, stopAt, *request); stop != nil {
		return stop
	}
	return nil
}

func checkSubscription(ctx context.Context, owner *routes.Owner, manager *access.Manager, request Request) error {
	if request.Auth == provider.OAuth && request.Provider == provider.Anthropic {
		return &SignInRequiredError{access.SignInUnverifiable}
	}
	if request.Provider != provider.OpenAI || request.Auth != provider.OAuth || request.AuthBindingID == "" || manager == nil {
		return &SignInRequiredError{access.SignInAbsent}
	}
	pin := routes.SubscriptionPin{Provider: request.Provider, Auth: request.Auth, BindingID: request.AuthBindingID}
	if state := owner.Preflight(ctx, pin, manager, nil); state != access.SignInUsable {
		return &SignInRequiredError{state}
	}
	return nil
}

func (e *Engine) credentialsForRequest(ctx context.Context, request Request) (provider.Credential, error) {
	own, ok, err := e.routes.OwnLogin(ctx, request.Provider, request.Auth)
	if err != nil {
		return provider.Credential{}, err
	}
	if ok {
		binding, err := own.Login(ctx)
		if err != nil {
			return provider.Credential{}, err
		}
		if request.AuthBindingID != "" && binding != request.AuthBindingID {
			return provider.Credential{}, access.ErrBindingMismatch
		}
		return provider.Credential{Mode: request.Auth, BindingID: binding}, nil
	}
	credential, err := e.config.Credentials.Get(ctx, request.Provider, request.Auth)
	if err != nil {
		return provider.Credential{}, err
	}
	if request.AuthBindingID != "" && credential.BindingID != request.AuthBindingID {
		return provider.Credential{}, access.ErrBindingMismatch
	}
	return credential, nil
}

func (active *activeRun) releaseCredential() {
	if active.releaseAuth != nil {
		active.releaseAuth()
	}
}
