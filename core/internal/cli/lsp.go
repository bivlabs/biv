package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/lsp"
)

func (c command) lsp(ctx context.Context, args []string) error {
	if len(args) == 1 && args[0] == "list" {
		var servers []lsp.Server
		if err := c.client.Call(ctx, http.MethodGet, "/v1/lsp", nil, &servers); err != nil {
			return err
		}
		return c.print(servers)
	}
	if len(args) == 2 && (args[0] == "status" || args[0] == "stop") {
		method := http.MethodGet
		if args[0] == "stop" {
			method = http.MethodDelete
		}
		var server lsp.Server
		if err := c.client.Call(ctx, method, "/v1/lsp/"+url.PathEscape(args[1]), nil, &server); err != nil {
			return err
		}
		return c.print(server)
	}
	if len(args) >= 2 && args[0] == "install" {
		return lspInstall(ctx, c.directory, args[1:], c.io.Out, c.io.Err)
	}
	if len(args) == 0 || args[0] != "start" {
		return errUsage
	}
	flags := flag.NewFlagSet("lsp start", flag.ContinueOnError)
	flags.SetOutput(c.io.Err)
	var request lsp.StartRequest
	flags.StringVar(&request.RequestID, "request-id", rand.Text(), "idempotency ID; identical retries do not restart")
	flags.StringVar(&request.Workspace, "workspace", ".", "workspace root")
	flags.StringVar(&request.LanguageID, "language", "", "LSP language identifier, for example go")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() == 0 || request.LanguageID == "" {
		return errUsage
	}
	absolute, err := filepath.Abs(request.Workspace)
	if err != nil {
		return err
	}
	request.Workspace, request.Argv = absolute, flags.Args()
	var server lsp.Server
	if err := c.client.Call(ctx, http.MethodPost, "/v1/lsp", request, &server); err != nil {
		return err
	}
	if err := c.print(server); err != nil {
		return err
	}
	if server.State != "running" {
		return fmt.Errorf("language server is %s: %s", server.State, server.Error)
	}
	return nil
}
