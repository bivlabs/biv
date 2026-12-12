package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
)

func (c command) models(ctx context.Context, args []string) error {
	if len(args) > 0 && args[0] == "roster" {
		return c.roster(ctx, args[1:])
	}
	if len(args) > 0 && args[0] == "default" {
		return c.modelDefault(ctx, args[1:])
	}
	if len(args) > 0 && args[0] == "slots" {
		return c.modelSlots(ctx, args[1:])
	}
	if len(args) == 0 || args[0] != "inspect" {
		return errUsage
	}
	flags := flag.NewFlagSet("models inspect", flag.ContinueOnError)
	flags.SetOutput(c.io.Err)
	name := flags.String("provider", "", "openai or anthropic")
	auth := flags.String("auth", "", "api-key or oauth")
	model := flags.String("model", "", "explicit model identifier")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if len(flags.Args()) != 0 {
		return errUsage
	}
	query := url.Values{"provider": {*name}, "auth": {*auth}, "model": {*model}}
	var info provider.ModelInfo
	if err := c.client.Call(ctx, http.MethodGet, "/v1/models?"+query.Encode(), nil, &info); err != nil {
		return err
	}
	return c.print(info)
}

func (c command) roster(ctx context.Context, args []string) error {
	switch {
	case len(args) == 1 && args[0] == "list":
	case len(args) == 3 && (args[0] == "add" || args[0] == "remove"):
	default:
		return errUsage
	}
	var document modelroster.Document
	if err := c.client.Call(ctx, http.MethodGet, "/v1/models/roster", nil, &document); err != nil {
		return err
	}
	if args[0] == "list" {
		return c.print(document)
	}
	name, model := args[1], args[2]
	models, ok := document.Providers[name]
	if !ok {
		return fmt.Errorf("unknown provider %q; use openai or anthropic", name)
	}
	if args[0] == "add" {
		if !slices.Contains(models, model) {
			document.Providers[name] = append(models, model)
		}
	} else {
		document.Providers[name] = slices.DeleteFunc(models, func(id string) bool { return id == model })
	}
	if err := c.client.Call(ctx, http.MethodPut, "/v1/models/roster", document, &document); err != nil {
		return err
	}
	return c.print(document)
}

func (c command) modelSlots(ctx context.Context, args []string) error {
	var set struct {
		Slots []modelroster.Slot `json:"slots"`
	}
	switch {
	case len(args) == 0:
		if err := c.client.Call(ctx, http.MethodGet, "/v1/models/slots", nil, &set); err != nil {
			return err
		}
	case len(args) == 1 && args[0] == "set":
		decoder := json.NewDecoder(io.LimitReader(c.io.In, 64<<10))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&set); err != nil {
			return fmt.Errorf("model slots from stdin: %w", err)
		}
		if err := c.client.Call(ctx, http.MethodPut, "/v1/models/slots", set, &set); err != nil {
			return err
		}
	default:
		return errUsage
	}
	return c.print(set)
}

func (c command) modelDefault(ctx context.Context, args []string) error {
	var pinned struct {
		Default *modelroster.Default `json:"default"`
	}
	var err error
	switch {
	case len(args) == 0:
		err = c.client.Call(ctx, http.MethodGet, "/v1/models/default", nil, &pinned)
	case args[0] == "set" && (len(args) == 3 || len(args) == 4):
		value := modelroster.Default{Provider: args[1], Auth: "oauth", Model: args[2]}
		if len(args) == 4 {
			value.Effort = args[3]
		}
		err = c.client.Call(ctx, http.MethodPut, "/v1/models/default", value, &pinned)
	case len(args) == 1 && args[0] == "clear":
		err = c.client.Call(ctx, http.MethodDelete, "/v1/models/default", nil, &pinned)
	default:
		return errUsage
	}
	if err != nil {
		return err
	}
	return c.print(pinned)
}
