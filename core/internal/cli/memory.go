package cli

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/memory"
)

func (c command) memory(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	flags := flag.NewFlagSet("memory "+args[0], flag.ContinueOnError)
	flags.SetOutput(c.io.Err)
	scope := flags.String("scope", "user", "user or workspace; list/search also accept all")
	workspace := flags.String("workspace", ".", "exact workspace path for workspace/all scope")
	requestID := flags.String("request-id", rand.Text(), "idempotency identifier")
	revision := flags.Uint64("expected-revision", 0, "current revision; 0 only creates new entries")
	content := flags.String("content", "", "note content")
	stdin := flags.Bool("stdin", false, "read note content from stdin")
	query := flags.String("query", "", "case-insensitive substring for search")
	retracted := flags.Bool("include-retracted", false, "include tombstones in list/search")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	key := memory.Key{Scope: *scope}
	if *scope != "user" {
		absolute, err := filepath.Abs(*workspace)
		if err != nil {
			return err
		}
		key.Workspace = absolute
	}
	values := url.Values{"scope": {key.Scope}, "workspace": {key.Workspace}}
	rest := flags.Args()
	path := "/v1/memory"
	method := http.MethodGet
	var body any
	switch args[0] {
	case "list", "search":
		if len(rest) != 0 || *stdin {
			return errUsage
		}
		values.Set("q", *query)
		if *retracted {
			values.Set("include_retracted", "true")
		}
	case "get", "history", "put", "retract":
		if len(rest) != 1 {
			return errUsage
		}
		key.ID = rest[0]
		if args[0] == "get" || args[0] == "history" {
			if *stdin {
				return errUsage
			}
			path += "/" + url.PathEscape(key.ID)
			if args[0] == "history" {
				path += "/history"
			}
			break
		}
		if *stdin && *content != "" || args[0] == "retract" && (*stdin || *content != "") {
			return errUsage
		}
		if *stdin {
			data, err := io.ReadAll(io.LimitReader(c.io.In, memory.MaxContent+1))
			if err != nil {
				return err
			}
			*content = string(data)
		}
		method = http.MethodPost
		body = memory.Change{Key: key, RequestID: *requestID, ExpectedRevision: *revision,
			Content: *content, Retract: args[0] == "retract"}
	default:
		return errUsage
	}
	var result json.RawMessage
	if err := c.client.Call(ctx, method, path+"?"+values.Encode(), body, &result); err != nil {
		return err
	}
	return c.print(result)
}
