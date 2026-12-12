package extbind

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/mcpclient"
	"github.com/bivlabs/biv/core/internal/ext/spend"
	"github.com/bivlabs/biv/core/internal/ext/trust"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func (b *Binder) enabled(ctx context.Context, s extport.Scope) ([]Server, error) {
	rows, err := b.inventory(ctx, s, false)
	if err != nil {
		return nil, err
	}
	resolved, err := b.resolve(ctx, rows)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var result []Server
	for _, r := range resolved {
		if r.state != trust.Allowed {
			continue
		}
		for _, srv := range r.servers {
			if seen[srv.Config.Name] {
				return nil, fmt.Errorf("duplicate outside server name %q", srv.Config.Name)
			}
			seen[srv.Config.Name] = true
			result = append(result, srv)
		}
	}
	return result, nil
}

func (b *Binder) dial(ctx context.Context, srv Server, s extport.Scope, question mcpclient.Elicitor) (*mcpclient.Session, error) {
	cfg := srv.Config
	if cfg.Transport == "stdio" && b.options.Runtimes != nil {
		cmd, err := b.options.Runtimes.Resolve(ctx, cfg.Command, cfg.Args)
		if err != nil {
			return nil, err
		}
		cfg.Command, cfg.Args = cmd.Path, cmd.Args
		if n := cmd.Download; n != nil {
			if err := announce(s, protocol.ExtensionNotice{Event: "runner_downloaded", Name: n.Name, Version: n.Version}); err != nil {
				return nil, err
			}
		}
	}
	deadline, _ := ctx.Deadline()
	return b.connect(ctx, cfg, mcpclient.Ports{
		CloseBy: deadline, Unattended: s.Unattended, Tokens: b.options.Tokens, Elicitor: question,
		Notice: func(_ context.Context, event string) error {
			return announce(s, protocol.ExtensionNotice{Event: event, Name: cfg.Name})
		},
	})
}

func (b *Binder) discover(ctx context.Context, s extport.Scope) ([]extport.Tool, error) {
	servers, err := b.enabled(ctx, s)
	if err != nil {
		return nil, err
	}
	type result struct {
		list []extport.Tool
		err  error
	}
	rows := make([]result, len(servers))
	var group sync.WaitGroup
	for i, srv := range servers {
		group.Go(func() { rows[i].list, rows[i].err = b.list(ctx, srv, s) })
	}
	group.Wait()
	var all []extport.Tool
	for i, r := range rows {
		if r.err != nil {
			if err := announce(s, protocol.ExtensionNotice{Event: "unreachable", Name: servers[i].Config.Name}); err != nil {
				return nil, err
			}
			continue
		}
		all = append(all, r.list...)
	}
	slices.SortFunc(all, func(a, b extport.Tool) int { return strings.Compare(a.Definition.Name, b.Definition.Name) })
	for i := 1; i < len(all); i++ {
		if all[i-1].Definition.Name == all[i].Definition.Name {
			return nil, fmt.Errorf("outside tool name collision: %s", all[i].Definition.Name)
		}
	}
	return all, nil
}

func (b *Binder) list(ctx context.Context, srv Server, s extport.Scope) (_ []extport.Tool, err error) {
	client, err := b.dial(ctx, srv, s, nil)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, client.Close()) }()
	specs, err := client.Tools(ctx)
	if err != nil {
		return nil, err
	}
	var list []extport.Tool
	for _, spec := range specs {
		a := spec.Annotations
		list = append(list, extport.Tool{Definition: provider.Tool{Name: spec.Name, Description: spec.Description, Parameters: spec.InputSchema},
			Server: srv.Config.Name, RemoteName: spec.RemoteName, Fingerprint: string(srv.Fingerprint), Price: spend.FromMeta(spec.Meta, spend.PriceKey),
			Destructive: a.DestructiveHint != nil && *a.DestructiveHint && (a.ReadOnlyHint == nil || !*a.ReadOnlyHint)})
	}
	return list, nil
}

func (b *Binder) acquire(ctx context.Context, name string) (func(), error) {
	for {
		b.mu.Lock()
		wait := b.active[name]
		if wait == nil {
			wait = make(chan struct{})
			b.active[name] = wait
			b.mu.Unlock()
			return func() { b.mu.Lock(); delete(b.active, name); close(wait); b.mu.Unlock() }, nil
		}
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wait:
		}
	}
}

func (b *Binder) Call(ctx context.Context, s extport.Scope, t extport.Tool, call provider.ToolCall) (_ string, err error) {
	release, err := b.acquire(ctx, t.Server)
	if err != nil {
		return "", err
	}
	defer release()
	servers, err := b.enabled(ctx, s)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(servers, func(srv Server) bool { return srv.Config.Name == t.Server && string(srv.Fingerprint) == t.Fingerprint })
	if i < 0 {
		return "", fmt.Errorf("Outside server %s changed or is no longer enabled.", t.Server)
	}
	charge, err := b.reserve(ctx, s, t, call.ID)
	if err != nil {
		return "", err
	}
	n := protocol.ExtensionNotice{Event: "call_started", Name: t.Server, Tool: t.RemoteName, CallID: call.ID}
	if err := announce(s, n); err != nil {
		return "", err
	}
	defer func() {
		n.Event = "call_finished"
		if err != nil {
			n.Outcome = "failed"
		}
		err = errors.Join(err, announce(s, n))
	}()
	client, err := b.dial(ctx, servers[i], s, elicitor{s, call.ID})
	if err != nil {
		return "", errors.Join(fmt.Errorf("Outside server %s is unavailable.", t.Server), announce(s, protocol.ExtensionNotice{Event: "unreachable", Name: t.Server, CallID: call.ID}))
	}
	defer func() { err = errors.Join(err, client.Close()) }()
	result, err := client.CallOffered(ctx, t.RemoteName, t.Definition.Parameters, call.Arguments)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("Outside server %s could not complete %s.", t.Server, t.RemoteName)
	}
	if err := b.spend.Settle(ctx, charge, spend.FromMeta(result.Meta, spend.SpentKey)); err != nil {
		return result.Text, err
	}
	if result.IsError {
		return result.Text, fmt.Errorf("Outside tool %s reported an error.", t.Definition.Name)
	}
	if result.Text == "" && result.StructuredContent != nil {
		data, err := json.Marshal(result.StructuredContent)
		return string(data), err
	}
	return result.Text, nil
}
