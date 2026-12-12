package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/bivlabs/biv/core/internal/agent/routes"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
)

type ModelCatalogQuery struct {
	Provider provider.Name     `json:"provider"`
	Auth     provider.AuthMode `json:"auth"`
}

func (e *Engine) ModelCatalog(ctx context.Context, query ModelCatalogQuery) (provider.ModelCatalog, error) {
	if (query.Provider != provider.OpenAI && query.Provider != provider.Anthropic) ||
		(query.Auth != provider.APIKey && query.Auth != provider.OAuth) {
		return provider.ModelCatalog{}, ErrInvalid
	}
	backend, err := e.routes.Backend(ctx, query.Provider, query.Auth)
	if err != nil {
		return provider.ModelCatalog{}, err
	}
	cataloger, ok := backend.(provider.ModelCataloger)
	if named, byName := backend.(provider.NameDescriber); !ok && byName {
		return e.rosterCatalog(query, named)
	}
	if !ok {
		return provider.ModelCatalog{}, fmt.Errorf("%w: model catalog is unavailable", ErrInvalid)
	}
	request, release, err := e.acquireAuth(ctx, Request{Provider: query.Provider, Auth: query.Auth})
	if err != nil {
		return provider.ModelCatalog{}, err
	}
	if release != nil {
		defer release()
	}
	credential, err := e.credentialsForRequest(ctx, request)
	if err != nil {
		return provider.ModelCatalog{}, err
	}
	call, releaseSlot, err := e.admitModel(ctx, nil, request, "model_catalog")
	if err != nil {
		return provider.ModelCatalog{}, err
	}
	defer releaseSlot()
	catalog, err := cataloger.ModelCatalog(ctx, credential)
	e.modelBackoff(call, err)
	if err == nil {
		for _, info := range catalog.Models {
			e.windows.remember(ModelQuery{query.Provider, query.Auth, info.Model}, info, e.now())
		}
	}
	return catalog, err
}

func modelChooser(e *Engine, run Run) func(context.Context, string, modelroster.Ask) (modelroster.ChoiceResult, error) {
	return func(ctx context.Context, callID string, ask modelroster.Ask) (modelroster.ChoiceResult, error) {
		sum := sha256.Sum256([]byte(string(run.ID) + "/" + callID))
		return ChooseConversationModel(ctx, e, string(run.SessionID), run.Request, run.Request.unattended(), "choose-"+hex.EncodeToString(sum[:12]), ask)
	}
}

func ChooseConversationModel(ctx context.Context, e *Engine, thread string, current Request, unattended bool, key string, ask modelroster.Ask) (modelroster.ChoiceResult, error) {
	q := current
	claude, err := e.routes.Backend(ctx, provider.Anthropic, provider.OAuth)
	return e.Roster.Choose(ctx, modelroster.ChoiceInput{Ask: ask, Key: key,
		Thread: thread, Slot: q.ModelSlot, Unattended: unattended, ClaudeOn: err == nil && claude != nil,
		ClaudeOpen: func(ctx context.Context, route modelroster.Choice, stopAt int) (string, error) {
			return chooseClaudeOpen(ctx, e, route, stopAt)
		},
		Current: modelroster.Choice{Provider: string(q.Provider), Auth: string(q.Auth), Model: q.Model, Effort: q.Reasoning.Effort},
		Catalog: func(ctx context.Context) (map[string]json.RawMessage, bool) {
			ctx, cancel := context.WithTimeout(ctx, waitOr(e.waits.windowLookup, windowLookupTimeout))
			defer cancel()
			catalog, err := e.ModelCatalog(ctx, ModelCatalogQuery{Provider: provider.OpenAI, Auth: provider.OAuth})
			if err != nil {
				return nil, false
			}
			records := make(map[string]json.RawMessage, len(catalog.Models))
			for _, info := range catalog.Models {
				records[info.Model] = info.Capabilities
			}
			return records, true
		},
		Efforts: func(ctx context.Context, name, model string) ([]string, bool) {
			route := Request{Provider: provider.Name(name), Auth: provider.OAuth, Model: model}
			if route.Provider == q.Provider && route.Auth == q.Auth {
				route.AuthBindingID = q.AuthBindingID
			}
			KnowEfforts(ctx, e, route)
			return e.windows.efforts(ModelQuery{route.Provider, route.Auth, route.Model})
		}})
}

func chooseClaudeOpen(ctx context.Context, e *Engine, route modelroster.Choice, stopAt int) (string, error) {
	own, delegated, err := e.routes.OwnLogin(ctx, provider.Anthropic, provider.OAuth)
	if err != nil {
		return modelroster.ChoiceSignInNeeded, nil
	}
	if delegated {
		if _, err := own.Login(ctx); err != nil {
			return modelroster.ChoiceSignInNeeded, ctx.Err()
		}
	}
	statuses, err := e.Quota.Routing()
	if err != nil {
		return "", err
	}
	if left, _ := routes.PlanLeft(statuses, route, e.now()); left != nil && *left <= float64(stopAt) {
		return modelroster.ChoicePlanStopped, nil
	}
	return "", nil
}

func (e *Engine) rosterCatalog(query ModelCatalogQuery, named provider.NameDescriber) (provider.ModelCatalog, error) {
	names, err := e.Roster.Models(string(query.Provider))
	if err != nil {
		return provider.ModelCatalog{}, err
	}
	catalog := provider.ModelCatalog{Provider: query.Provider, Auth: query.Auth, Source: "roster",
		Models: make([]provider.ModelInfo, 0, len(names)), Native: json.RawMessage("null")}
	for _, name := range names {
		info := named.DescribeName(name)
		info.Provider, info.Auth = query.Provider, query.Auth
		catalog.Models = append(catalog.Models, info)
	}
	return catalog, nil
}
