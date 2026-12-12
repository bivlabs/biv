package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/protocol"
)

func (c command) help(names ...string) error {
	catalog := protocol.CommandCatalog()
	if len(names) > 0 {
		for _, spec := range catalog {
			if spec.CLI.Name == names[0] {
				_, err := fmt.Fprintf(c.io.Out, "Usage: biv %s\n\n%s\n\nExample: %s\n\nUse command -h (or MODE -h) for its flags.\n",
					strings.TrimSpace(spec.CLI.Name+" "+spec.CLI.Arguments), spec.Description, spec.CLI.Example)
				return err
			}
		}
		return errUsage
	}
	var text strings.Builder
	text.WriteString(`Biv task client

Usage: biv [CONNECTION FLAGS] [-c | -r | --session ID] [--workspace CORE_PATH]
       biv [CONNECTION FLAGS] COMMAND [ARGS]

With no command, open Biv in this folder: the newest conversation here, or a new
one when there is none; /new starts a fresh one. -c (--continue) does the same and
is kept for scripts, -r (--resume) opens the list of past conversations to pick
one, and --session an existing one by its ID.
--workspace selects a core-machine path and disables local Git inspection.
Connection flags precede the command:
  --core-socket PATH                 Exact socket: RPC for the screen and -p, HTTP for legacy commands
  --capability-file PATH             Private task capability for that socket
  --management-capability-file PATH  Private auth management delivery
  -h, --help                        Show this help offline

Commands (run/plan -h and flag-bearing subcommand MODE -h show detailed flags):
`)
	for _, spec := range catalog {
		if spec.CLI.Name == "" {
			continue
		}
		fmt.Fprintf(&text, "  %-48s %s\n", strings.TrimSpace(spec.CLI.Name+" "+spec.CLI.Arguments), spec.Description)
		fmt.Fprintf(&text, "    Example: %s\n", spec.CLI.Example)
	}
	text.WriteString(`
The screen lists its commands under /help. Use biv --version for the client identity.
Use biv skills to browse; --skill on run and plan takes a skill name, scope/id
or scope/id@sha256.

help, --version, config show and completion are offline.
config show also accepts --session and --workspace before the command.
An explicitly registered execution service is prepared on demand for runtime work.
An explicit --core-socket stays connect-only; no runtime or profile is guessed.
Interrupting attach only disconnects; it never cancels a run.
Headless runtime commands emit receipts and events as complete JSON.

For programs: run, plan and attach take --output text|json|stream-json.
text (the default) prints the receipt and events as JSON lines; stream-json
prints the events, then one {"kind":"result",...} line; json prints only that
result. --questions return (the default with json and stream-json) stops at a
pending question, reports state needs_answer and leaves the run waiting;
'biv answer RUN --question ID' answers it and 'biv attach RUN --output
json' follows the run again. --code-map defaults to on when the engine
advertises runtime.code-map.v1.

With -p, --json writes one receipt. Its outcome determines the exit code:
done 0, failed 1, needs_answer 2, needs_owner 3, limit 4, sign_in_required 5,
empty 6, denied 7, cancelled 130. Invalid input exits 2 without a receipt.
--stream-json first writes this run's own Biv Core notifications as they
arrive, one JSON-RPC message per line ({"jsonrpc":"2.0","method":...}), then
the receipt as --json writes it, the only line without "method". These are
not the event records of run --output stream-json, and nothing is read back
from them. --image PATH (repeatable, at most eight) attaches a PNG, JPEG, GIF
or WebP picture; a file that is too large or not a picture exits 2 before
anything runs. --name and --came-from name the run and say where it came from
(such as cron), each at most 120 characters on one line; the model never sees
them. --request-id ID makes the request safe to send again: the same ID never
starts a second run, and with other words or another prompt it exits 1
without a receipt. biv sessions list --name or --came-from finds the runs.
--tools NAME[,NAME...] offers this request and its helpers only those tools
(built-ins, mcp__<service>__<tool>, search_web, image_generation) and
--no-tools none; the next request has every tool. A named tool never offered
is listed in the receipt's tools_not_offered. --no-keep removes the
conversation the run starts (or, with --continue, the one it continues into)
once the run ends; it can be brought back for 7 days. It does not go with --resume.

Legacy command exit codes:
  0  the run completed (or the command succeeded)
  1  any other error, such as an unreadable engine response
  2  usage error: invalid command, flag or request
  3  the runtime is not reachable or nothing was run
  4  the engine lacks a needed feature
  5  the engine refused the request (HTTP 4xx, including 429 client limits)
  6  the run ended failed, cancelled or interrupted
  7  the run waits on a question
`)
	_, err := fmt.Fprint(c.io.Out, text.String())
	return err
}

type configuration struct {
	Endpoint struct {
		Socket      string `json:"socket"`
		Source      string `json:"source"`
		ConnectOnly bool   `json:"connect_only"`
	} `json:"endpoint"`
	Registration struct {
		Path    string                   `json:"path"`
		Present bool                     `json:"present"`
		Ignored bool                     `json:"ignored"`
		Public  *activation.Registration `json:"public,omitempty"`
	} `json:"registration"`
	Capability           configuredCapability `json:"capability"`
	ManagementCapability configuredCapability `json:"management_capability"`
	CurrentDirectory     string               `json:"current_directory"`
	Workspace            string               `json:"workspace"`
	WorkspaceSource      string               `json:"workspace_source"`
	Session              string               `json:"session"`
	Display              struct {
		FullScreen bool `json:"full_screen"`
		NoColor    bool `json:"no_color"`
	} `json:"display"`
}

type configuredCapability struct {
	Path       string `json:"path"`
	Configured bool   `json:"configured"`
}

func (c command) configShow(socket, registrationPath, capability, management, workspace, session string, explicit, workspaceSet bool) error {
	var value configuration
	value.Endpoint.Socket, value.Endpoint.Source = socket, "default"
	value.Endpoint.ConnectOnly = true
	value.Registration.Path, value.Registration.Ignored = registrationPath, explicit
	if explicit {
		value.Endpoint.Source = "flag"
	} else {
		registration, err := activation.ReadRegistration(registrationPath)
		if err != nil {
			return err
		}
		value.Registration.Public = registration
		value.Registration.Present = registration != nil
		if registration != nil {
			value.Endpoint.Socket = filepath.Join(registration.Directory, "core.sock")
			value.Endpoint.Source, value.Endpoint.ConnectOnly = "registration", false
			capability, management = registration.CapabilityFile, registration.ManagementCapabilityFile
		}
	}
	value.Capability = configuredCapability{Path: capability, Configured: capability != ""}
	value.ManagementCapability = configuredCapability{Path: management, Configured: management != ""}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("locate workspace: %w", err)
	}
	value.CurrentDirectory, value.Workspace, value.WorkspaceSource = cwd, cwd, "cwd"
	if workspaceSet {
		value.Workspace, value.WorkspaceSource = filepath.Clean(workspace), "flag"
	}
	value.Session = session
	value.Display.FullScreen = os.Getenv("BIV_SCREEN") == "full"
	value.Display.NoColor = os.Getenv("NO_COLOR") != ""
	return c.print(value)
}
