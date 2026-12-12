package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"time"

	"github.com/bivlabs/biv/core/internal/authflow"
)

type loginOptions struct {
	Start    authflow.StartRequest
	ResumeID string
	Cancel   bool
	Browser  bool
}

func (c command) login(ctx context.Context, options loginOptions) error {
	var info authflow.Info
	path := "/v1/auth/logins"
	if options.ResumeID != "" {
		path += "/" + url.PathEscape(options.ResumeID)
		method := http.MethodGet
		if options.Cancel {
			method = http.MethodDelete
		}
		if err := c.client.Call(ctx, method, path, nil, &info); err != nil {
			return err
		}
		if info.LoginID != options.ResumeID {
			return fmt.Errorf("execution service returned a different login identity")
		}
		if options.Cancel {
			return c.print(info)
		}
	} else {
		if err := c.client.Call(ctx, http.MethodPost, path, options.Start, &info); err != nil {
			return err
		}
		if info.Provider != options.Start.Provider {
			return fmt.Errorf("execution service changed the selected login provider")
		}
	}
	if info.LoginID == "" || info.Sequence == 0 || info.ExpiresAt.IsZero() {
		return fmt.Errorf("execution service returned an incomplete login receipt")
	}
	if info.State.Terminal() {
		return c.loginResult(info)
	}
	if _, err := fmt.Fprintf(c.io.Err, "Login ID: %s\n", info.LoginID); err != nil {
		return err
	}
	if info.State == authflow.AwaitingAuthorization {
		if info.AuthorizationURL == "" {
			return fmt.Errorf("execution service returned no authorization URL")
		}
		if _, err := fmt.Fprintln(c.io.Err, "Authorize in your browser:\n"+info.AuthorizationURL); err != nil {
			return err
		}
		if options.Browser {
			if err := exec.CommandContext(ctx, "/usr/bin/open", info.AuthorizationURL).Run(); err != nil {
				return fmt.Errorf("open browser; login %s remains active and can be observed with --login-id: %w", info.LoginID, err)
			}
		}
	}
	observeCtx, cancel := context.WithDeadline(ctx, info.ExpiresAt.Add(time.Second))
	defer cancel()
	if err := c.client.LoginEvents(observeCtx, info.LoginID, info.Sequence, func(event authflow.Event) error {
		info = event.Info
		return nil
	}); err != nil {
		return err
	}
	if !info.State.Terminal() {
		return fmt.Errorf("login observation ended before completion; resume with --login-id %s", info.LoginID)
	}
	return c.loginResult(info)
}

func (c command) loginResult(info authflow.Info) error {
	if info.State == authflow.Completed && (info.Result == nil || !info.Result.Snapshot.Configured ||
		info.Result.Snapshot.BindingID == "") {
		return fmt.Errorf("login completion has no committed credential receipt")
	}
	if err := c.print(info); err != nil {
		return err
	}
	if info.State != authflow.Completed {
		return fmt.Errorf("login %s ended %s: %s", info.LoginID, info.State, info.SanitizedError)
	}
	return nil
}
