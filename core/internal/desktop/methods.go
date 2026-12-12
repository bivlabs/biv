package desktop

import (
	"context"
	"errors"

	"github.com/bivlabs/biv/core/internal/images"
)

func (c *Client) Apps(ctx context.Context) ([]App, error) {
	var result AppsResult
	err := c.call(ctx, ListMethod, struct{}{}, &result)
	return result.Apps, err
}

type Observation struct {
	Tree  AXNode
	Image images.Ref
}

type PutImage func(context.Context, string, []byte) (images.Ref, error)

func (c *Client) Observe(ctx context.Context, window Window, put PutImage) (Observation, error) {
	ctx, cancel := context.WithTimeout(ctx, callLimit)
	defer cancel()
	var result ObserveResult
	if err := c.call(ctx, ObserveMethod, window, &result); err != nil {
		return Observation{}, err
	}
	image, err := consumeShot(ctx, c.dir, result.Screenshot, put)
	if err != nil {
		return Observation{}, err
	}
	return Observation{Tree: result.Tree, Image: image}, nil
}

func (c *Client) Resolve(ctx context.Context, action Action) (Target, error) {
	var result struct {
		Target
		Secure *bool `json:"secure_field"`
	}
	if err := c.call(ctx, ResolveMethod, action, &result); err != nil {
		return Target{}, err
	}
	if result.BundleID == "" || result.Secure == nil {
		return Target{}, errors.New("helper did not identify target app or field security")
	}
	result.Target.SecureField = *result.Secure
	return result.Target, nil
}

func (c *Client) Act(ctx context.Context, action Action) (ActResult, error) {
	var result ActResult
	err := c.call(ctx, ActMethod, action, &result)
	return result, err
}

func (c *Client) OpenPermission(ctx context.Context, pane Pane) error {
	return c.call(ctx, PermissionsMethod, OpenPermission{Pane: pane}, &struct{}{})
}
