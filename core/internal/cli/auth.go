package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/authflow"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
)

func (c command) auth(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	flags := flag.NewFlagSet("auth "+args[0], flag.ContinueOnError)
	flags.SetOutput(c.io.Err)
	nameFlag := flags.String("provider", "", "openai or anthropic")
	modeFlag := flags.String("auth", "oauth", "credential mode for logout: api-key or oauth")
	fromEnv := flags.Bool("from-env", false, "import the provider's API key environment variable")
	browser := flags.Bool("browser", true, "open the authorization URL in the default browser")
	requestID := flags.String("request-id", rand.Text(), "management retry identity")
	expectedRevision := flags.Uint64("expected-revision", 0, "expected authentication binding revision")
	loginID := flags.String("login-id", "", "observe an existing login instead of starting another")
	cancelLogin := flags.Bool("cancel", false, "explicitly cancel the selected login ID")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if len(flags.Args()) != 0 {
		return errUsage
	}
	if args[0] == "status" {
		var status []server.AuthEntry
		if err := c.client.Call(ctx, http.MethodGet, "/v1/auth", nil, &status); err != nil {
			return err
		}
		return c.print(status)
	}
	switch args[0] {
	case "set-key", "login", "refresh", "logout":
	default:
		return errUsage
	}
	if args[0] == "login" && *loginID != "" {
		return c.login(ctx, loginOptions{ResumeID: *loginID, Cancel: *cancelLogin, Browser: *browser})
	}
	if *loginID != "" || *cancelLogin {
		return errUsage
	}
	name := provider.Name(*nameFlag)
	if name != provider.OpenAI && name != provider.Anthropic {
		return fmt.Errorf("%w: select --provider openai or anthropic", errUsage)
	}
	if err := c.client.Call(ctx, http.MethodGet, "/v1/health", nil, nil); err != nil {
		return err
	}
	mode := provider.OAuth
	if args[0] == "set-key" {
		mode = provider.APIKey
	} else if args[0] == "logout" {
		mode = provider.AuthMode(*modeFlag)
		if mode != provider.APIKey && mode != provider.OAuth {
			return errUsage
		}
	}
	current, err := c.authEntry(ctx, name, mode)
	if err != nil {
		return err
	}
	revisionSet := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "expected-revision" {
			revisionSet = true
		}
	})
	if !revisionSet {
		*expectedRevision = current.Revision
	}
	switch args[0] {
	case "set-key":
		var key string
		var err error
		if *fromEnv {
			key, err = access.EnvironmentKey(name)
		} else {
			key, err = c.secret(ctx, "API key: ")
		}
		if err != nil {
			return err
		}
		key = strings.TrimSpace(key)
		if key == "" {
			return provider.ErrCredentials
		}
		var receipt access.Receipt
		if err := c.client.Call(ctx, http.MethodPost, "/v1/auth", server.AuthSave{
			RequestID: *requestID, ExpectedAuthRevision: expectedRevision, Provider: name,
			Credential: provider.Credential{Mode: provider.APIKey, AccessToken: key}}, &receipt); err != nil {
			return err
		}
		return c.print(receipt)
	case "login":
		return c.login(ctx, loginOptions{Start: authflow.StartRequest{RequestID: *requestID, Provider: name,
			ExpectedAuthRevision: *expectedRevision}, Browser: *browser})
	case "refresh":
		var receipt server.AuthRefreshReceipt
		if !current.Configured || current.BindingID == "" {
			return provider.ErrCredentials
		}
		if err := c.client.Call(ctx, http.MethodPost, "/v1/auth/"+string(name)+"/refresh",
			server.AuthRefresh{BindingID: current.BindingID, ExpectedAuthRevision: expectedRevision}, &receipt); err != nil {
			return err
		}
		return c.print(receipt)
	case "logout":
		var receipt access.Receipt
		if err := c.client.Call(ctx, http.MethodDelete, "/v1/auth/"+string(name)+"/"+string(mode),
			server.AuthDelete{RequestID: *requestID, ExpectedAuthRevision: expectedRevision}, &receipt); err != nil {
			return err
		}
		return c.print(receipt)
	default:
		return errUsage
	}
}

func (c command) authEntry(ctx context.Context, name provider.Name, mode provider.AuthMode) (server.AuthEntry, error) {
	var entries []server.AuthEntry
	if err := c.client.Call(ctx, http.MethodGet, "/v1/auth", nil, &entries); err != nil {
		return server.AuthEntry{}, err
	}
	for _, entry := range entries {
		if entry.Provider == name && entry.Mode == mode {
			return entry, nil
		}
	}
	return server.AuthEntry{}, fmt.Errorf("execution service did not report the selected authentication route")
}
