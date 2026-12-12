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
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/server"
)

type preparationRequest struct {
	Version          int          `json:"version"`
	RequiredFeatures []string     `json:"required_features,omitempty"`
	Setup            *clientSetup `json:"setup,omitempty"`
}

type preparationResult struct {
	Version int                `json:"version"`
	Started bool               `json:"started"`
	Runtime server.RuntimeInfo `json:"runtime"`
	Setup   *setupOutcome      `json:"setup,omitempty"`
}

func (c command) prepare(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("prepare", flag.ContinueOnError)
	flags.SetOutput(c.io.Err)
	stdin := flags.Bool("request-stdin", false, "read one versioned preparation request from stdin")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errUsage
	}
	request := preparationRequest{Version: 1}
	if *stdin {
		request = preparationRequest{}
		data, err := io.ReadAll(io.LimitReader(c.io.In, (4<<10)+1))
		if err != nil {
			return fmt.Errorf("read preparation request: %w", err)
		}
		if len(data) > 4<<10 {
			return fmt.Errorf("%w: preparation request exceeds 4 KiB", errUsage)
		}
		decoder := json.NewDecoder(strings.NewReader(string(data)))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			return fmt.Errorf("%w: invalid preparation request: %v", errUsage, err)
		}
		if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
			return fmt.Errorf("%w: trailing preparation request", errUsage)
		}
	}
	if request.Version != 1 || len(request.RequiredFeatures) > 16 {
		return fmt.Errorf("%w: unsupported preparation protocol or feature count", errUsage)
	}
	for i, feature := range request.RequiredFeatures {
		if feature == "" || len(feature) > 128 || strings.TrimSpace(feature) != feature ||
			slices.Contains(request.RequiredFeatures[:i], feature) {
			return fmt.Errorf("%w: invalid required feature", errUsage)
		}
	}
	var result preparationResult
	var err error
	if request.Setup != nil {
		if err := request.Setup.validate(); err != nil {
			return err
		}
		result, err = c.setupClient(ctx, request)
	} else {
		result, err = c.ensureRuntime(ctx, request)
	}
	if err != nil {
		return err
	}
	return c.print(result)
}

func (c command) probeRuntime(ctx context.Context, request preparationRequest) (server.RuntimeInfo, bool, error) {
	probeCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var info server.RuntimeInfo
	if err := c.client.Call(probeCtx, http.MethodGet, "/v1/health", nil, &info); err != nil {
		if ctx.Err() != nil {
			return info, false, ctx.Err()
		}
		var transport *url.Error
		if errors.As(err, &transport) {
			return info, false, nil
		}
		return info, false, fmt.Errorf("runtime readiness response: %w", err)
	}
	if info.Product != "biv-core" || info.Version != 1 || info.InstanceID == "" || info.PID <= 0 ||
		info.Socket != server.Socket(c.directory) || info.Directory != c.directory ||
		!slices.Contains(info.Features, server.PreparationFeature) {
		return info, false, fmt.Errorf("serving runtime has incompatible preparation identity; it was left running")
	}
	for _, feature := range request.RequiredFeatures {
		if !slices.Contains(info.Features, feature) {
			return info, false, fmt.Errorf("serving runtime lacks required feature %q; it was left running", feature)
		}
	}
	return info, true, nil
}

func (c command) awaitRuntime(ctx context.Context, request preparationRequest) (server.RuntimeInfo, error) {
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		info, ready, err := c.probeRuntime(ctx, request)
		if err != nil || ready {
			return info, err
		}
		select {
		case <-ctx.Done():
			return info, fmt.Errorf("runtime did not become ready; no instance was stopped: %w", ctx.Err())
		case <-tick.C:
		}
	}
}
