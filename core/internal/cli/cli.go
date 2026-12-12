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
	"os"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/buildinfo"
	"github.com/bivlabs/biv/core/internal/client"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/loginstart"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	"github.com/bivlabs/biv/core/internal/server"
)

type Streams struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

type command struct {
	directory string
	io        Streams
	client    *client.Client
	loginItem loginstart.Registrar
}

var errUsage = errors.New("invalid command; use 'biv-core help'")

func defaultDataDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home folder: %w", err)
	}
	return filepath.Join(home, ".biv", "core"), nil
}

func Run(ctx context.Context, args []string, streams Streams) error {
	if len(args) == 1 && args[0] == "version" {
		_, err := fmt.Fprintln(streams.Out, buildinfo.Version())
		return err
	}
	defaultDir, err := defaultDataDir()
	if err != nil {
		return err
	}
	flags := flag.NewFlagSet("biv-core", flag.ContinueOnError)
	flags.SetOutput(streams.Err)
	directory := flags.String("data-dir", defaultDir, "private data directory (default ~/.biv/core)")
	flags.Bool("operator", false, "")
	flags.Usage = func() {
		fmt.Fprintln(streams.Err, "Usage: biv-core [--data-dir DIR] COMMAND (see 'biv-core help')")
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	absolute, err := filepath.Abs(*directory)
	if err != nil {
		return err
	}
	cmd := command{directory: absolute, io: streams, client: client.New(server.Socket(absolute))}
	args = flags.Args()
	if len(args) != 0 && args[0] == "storage" {
		return (storageCommand{command: cmd}).run(ctx, args[1:])
	}
	if len(args) != 0 && args[0] == "computer" {
		return cmd.computer(ctx, args[1:])
	}
	if token, err := control.ReadOperatorToken(filepath.Join(absolute, "control")); err == nil {
		cmd.client = client.NewWithToken(server.Socket(absolute), token)
	}
	if len(args) == 0 {
		return cmd.help()
	}
	switch args[0] {
	case "help":
		return cmd.help()
	case "mcp-bridge":
		return claudecode.Pipe(os.Getenv(claudecode.BridgeSocketEnv), os.Getenv(claudecode.BridgeTokenEnv), cmd.io.In, cmd.io.Out)
	case "init", "start", "serve", "health", "stop", "recovery":
		return cmd.core(ctx, args)
	case "prepare":
		return cmd.prepare(ctx, args[1:])
	case "login-start":
		return cmd.loginStart(ctx, args[1:])
	case "client":
		return cmd.clients(ctx, args[1:])
	case "auth":
		return cmd.auth(ctx, args[1:])
	case "browser":
		return cmd.browser(ctx, args[1:])
	case "deps":
		return cmd.deps(ctx, args[1:])
	case "ext":
		return cmd.ext(ctx, args[1:])
	case "policy":
		return cmd.policy(args[1:])
	case "run":
		return cmd.submit(ctx, args)
	case "attach":
		return cmd.attach(ctx, args[1:])
	case "steer":
		return cmd.steer(ctx, args[1:])
	case "process":
		return cmd.process(ctx, args[1:])
	case "models":
		return cmd.models(ctx, args[1:])
	case "claude-code":
		return cmd.claudeCode(ctx, args[1:])
	case "quota":
		path := "/v1/quota"
		switch {
		case len(args) == 1:
		case len(args) == 3 && args[1] == "query" && (args[2] == "openai" || args[2] == "anthropic"):
			path += "/query?provider=" + args[2] + "&auth=oauth"
		default:
			return errUsage
		}
		var result json.RawMessage
		if err := cmd.client.Call(ctx, http.MethodGet, path, nil, &result); err != nil {
			return err
		}
		return cmd.print(result)
	case "diagnostics":
		var path string
		switch {
		case len(args) == 3 && args[1] == "body":
			path = "/v1/diagnostics/bodies/" + url.PathEscape(args[2])
		case len(args) == 2 && args[1] == "failures":
			path = "/v1/diagnostics/failures/summary"
		case len(args) == 3 && args[1] == "failures":
			path = "/v1/diagnostics/failures/summary?day=" + url.QueryEscape(args[2])
		default:
			return errUsage
		}
		var result json.RawMessage
		if err := cmd.client.Call(ctx, http.MethodGet, path, nil, &result); err != nil {
			return err
		}
		return cmd.print(result)
	case "sessions":
		return cmd.sessions(ctx, args[1:])
	case "task":
		return cmd.task(ctx, args[1:])
	case "memory":
		return cmd.memory(ctx, args[1:])
	case "skills":
		return cmd.skills(ctx, args[1:])
	case "lsp":
		return cmd.lsp(ctx, args[1:])
	case "remote":
		return cmd.remote(ctx, args[1:])
	case "status":
		path := "/v1/runs"
		if len(args) == 2 {
			path += "/" + args[1]
		} else if len(args) != 1 {
			return errUsage
		}
		var result json.RawMessage
		if err := cmd.client.Call(ctx, http.MethodGet, path, nil, &result); err != nil {
			return err
		}
		return cmd.print(result)
	case "cancel":
		if len(args) != 2 {
			return errUsage
		}
		return cmd.client.Call(ctx, http.MethodPost, "/v1/runs/"+args[1]+"/cancel", nil, nil)
	default:
		return errUsage
	}
}

func (c command) help() error {
	_, err := fmt.Fprintln(c.io.Out, `Biv Core execution runtime

Usage: biv-core [--data-dir DIR] COMMAND

  version                          Print this executable's build version
  init                             Explicitly initialize a private client authority
  start|serve|health|stop           Manage the independent runtime
  recovery                         Inspect quarantined journals
  storage status|migrate|verify|backup|restore|restore-rehearsal|rebuild-index
                                   Storage administration; see docs/operations.md
  diagnostics failures [YYYY-MM-DD] One local day of model failures
  diagnostics body ID              A failure's masked provider body
  prepare [--request-stdin]        Ensure one compatible shared runtime and emit its receipt;
                                   a request's setup section also delivers a client's capabilities
  login-start on|off|status --json Start this runtime once when you log in (default data directory only)
  client register|revoke           Manage scoped clients
  auth login|set-key|status|refresh|logout
                                   Configure an explicit credential mode
  browser configure|status|profile|forget  Configure Chromium or clear the Biv browser profile
  computer status                   Show the computer program's connection and reported permissions
computer resume                   Allow computer actions again after a stop
  deps fetch                       Fetch missing browser and runner dependencies
  deps python --json [--fetch]     Check for a Python to run calculations; fetch Biv's own if none
  ext list|enable ID|disable ID     Show or change extensions for this profile and current folder
  policy install PATH|list         Install/list immutable application-policy executables
  run                              Submit a diagnostic run (use run -h)
  attach [--after N] RUN            Replay/follow events without owning the run
  status [RUN]                     List runs or inspect one
  cancel RUN                       Explicitly cancel a run
  sessions import FILE --workspace DIR
                                   Bring an exported jsonl session back as a new session; prints its ID
  steer [--text TEXT|--stdin] RUN   Queue a durable instruction for the next boundary
  process start|list|status|attach|write|cancel
                                   Manage exec-authorized persistent pipe sessions
  models inspect                   Inspect the explicitly selected model and auth route
  models roster list|add PROVIDER MODEL|remove PROVIDER MODEL
                                   Read or edit the ordered model roster
  models default [set PROVIDER MODEL [EFFORT]|clear]
                                   Read, pin or clear the default subscription route for new work
  models slots [set]               Show the model slots; set replaces them with JSON read from stdin
  claude-code status|enable --accept-terms [EXECUTABLE]|disable
                                   Run the Claude subscription through your own Claude Code;
                                   a running runtime applies the change to its next run
  quota [query PROVIDER]           Show the plan windows subscription routes last reported;
                                   query asks the provider unless a report is under 30 seconds old
  task spawn|team|list|status|wait|send|cancel
                                   Coordinate explicitly budgeted child runs
  memory list|search|get|put|retract|history
                                   Manage scoped revisioned reference notes
  skills packs list|add DIR|remove DIR
                                   Manage runtime-wide skill pack roots
  skills folders show|allow|decline DIR
                                   Show or decide whether a folder's own .agents/skills load
  lsp start|list|status|stop         Own explicit language-server processes (use start -h)
  lsp install [--json [--check]] LANGUAGE...
                                   Install the code map's pinned go, python or typescript server
  remote connect                   Forward a remote core socket over explicit foreground SSH

Interrupting attach only disconnects. Commands require 'biv-core start' first.
remote connect instead selects an already-running remote core; it needs no local core.
Biv is a separate client. No visual TUI is installed; biv setup turns login-start on.`)
	return err
}

func (c command) print(value interface{}) error {
	return json.NewEncoder(c.io.Out).Encode(value)
}

func (c command) follow(ctx context.Context, id core.RunID, cursor uint64) error {
	if err := c.client.Events(ctx, id, cursor, func(event core.Event) error { return c.print(event) }); err != nil {
		return err
	}
	var run core.Run
	if err := c.client.Call(ctx, http.MethodGet, "/v1/runs/"+string(id), nil, &run); err != nil {
		return err
	}
	if run.State != core.Completed {
		return fmt.Errorf("run %s is %s: %s", id, run.State, run.Error)
	}
	return nil
}
