<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="../docs/assets/biv-core-lockup-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="../docs/assets/biv-core-lockup-light.svg">
    <img alt="Biv Core" src="../docs/assets/biv-core-lockup-light.svg" width="240">
  </picture>
</p>

<p align="center">
  <b>The local engine behind Biv.</b><br>Holds your accounts and runs every model call, tool, and conversation on this Mac.
</p>

<p align="center">
  <a href="#install">Install</a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="#accounts">Accounts</a> ·
  <a href="#model-slots">Model slots</a> ·
  <a href="#documentation">Documentation</a> ·
  <a href="README.ko.md">한국어</a>
</p>

Biv Core is the local engine that runs behind [Biv](../README.md) on this Mac. It keeps your accounts, running work, and tool execution in one place behind a private socket, so Biv keeps none of your credentials and work keeps going after you close the terminal window.

> [!NOTE]
> **Public beta** for macOS on Apple silicon: it works today and will still change. It also builds on Linux, where it isn't tested yet.

## What it does

A session is one conversation in a folder, and each request in it is a run.

- **Model access.** Your ChatGPT subscription, your Claude subscription through your installed Claude Code, and OpenAI or Anthropic API keys. A run asked for by provider, sign-in and model stays on them, and the next runs in its session keep them. A failure never moves the work to another account or to an API key; only a [model slot](#model-slots) chooses between its two subscription models, by the rules below.
- **Tools.** Files, shell commands and long-lived terminal processes. Web search through the provider's own search, and web page reading. A code map from language servers: symbols, definitions, references and diagnostics. Documents read by type: PDF, images, Office and OpenDocument files, EPUB, HWP and HWPX, and Jupyter notebooks. A browser, moments of a video through `biv-video`, and apps on this Mac through `biv-computer` once Biv starts it.
- **Durable runs.** Every run is journaled. Continue a session, fork it after any turn, export a session and import it again. After a restart, unfinished runs show as interrupted; their effects are never replayed.
- **Long work.** Native compaction, bounded retries, goals with budgets, child tasks and teams, task graphs, steering and a follow-up queue.
- **Memory and skills.** Scoped, revisioned memory notes. Skills from registered packs and `.agents/skills` folders, offered to the model within a size budget. A folder's own skills load only after you allow that folder, once.
- **Guard rails.** Grants and folder scopes for each client. An accident guard that refuses commands such as `sudo` or a force push, and a `guarded` policy that asks once before a dangerous call such as `git push`. A completion audit that holds a goal back while the result has unbacked claims, new TODOs or skipped tests.
- **Usage in view.** The plan windows your subscriptions report (how much is left and when it resets), token usage and machine load.

## Install

Most people install Biv Core together with [Biv](../README.md), in one line:

```sh
curl -fsSL https://github.com/bivlabs/biv/releases/latest/download/install.sh | sh
```

It works on macOS with Apple silicon. It downloads the release's four signed programs from GitHub, checks each one against the release's pinned inventory and its Developer ID signature record, and puts them in `~/.biv/bin` (set `BIV_INSTALL_DIR` for another folder). It adds that folder to your `PATH` in your shell's login file (`~/.zprofile` for zsh). When you run it in a terminal, it goes straight on to `biv setup`, which starts Biv Core and connects Biv to it, so you never need a Biv Core command.

If you use Go 1.26 or newer, you can build it from a clone instead. The module asks for the Go 1.27.4 toolchain, which `go` downloads on its own.

```sh
git clone https://github.com/bivlabs/biv
cd biv/core
GOWORK=off go build -o ../bin/biv-core ./cmd/biv-core
```

After you replace Biv Core with another build, run `biv setup` again: Biv starts only the build that was registered for it.

## Quick start

To run Biv Core directly:

```sh
biv-core init                                # create this Mac's private runtime folder
biv-core start                               # start Biv Core in the background
biv-core auth login --provider openai        # ChatGPT: finish sign-in in the browser
biv-core claude-code enable --accept-terms   # Claude: run it through your installed Claude Code
biv-core run --provider openai --auth oauth --model MODEL \
  --prompt 'Summarize this repository'
biv-core status                              # list runs
biv-core stop
```

These commands act with this Mac's administration key, which only your user account can read. `biv-core help` lists every command. Biv Core keeps its data in `~/.biv/core`; use `--data-dir DIR` for another folder.

## Accounts

| Route | How it signs in |
|---|---|
| ChatGPT subscription | In your browser on OpenAI's sign-in page (OpenAI's page shows the name "Codex" during sign-in). OpenAI's terms apply. |
| Claude subscription | Only through your installed [Claude Code](https://code.claude.com), which keeps its own sign-in (Biv Core never reads that token). Read [Anthropic's terms](https://code.claude.com/docs/en/legal-and-compliance) first; this route stays off until you accept them. |
| OpenAI or Anthropic API key | Typed into a hidden prompt or imported from your environment, and stored encrypted. Used only when you choose an API-key model. |

## Model slots

A slot is a named choice of model. A client asks for a slot by name, and Biv Core resolves it to a model. Each slot names a model on a subscription route and may name a fallback model on the other provider's subscription. When the first model's plan has `switch_at_percent` or less left and the fallback has more, the fallback takes the run; in a Biv conversation, only after you have let the work move to your other subscription. A route without a usable sign-in (no stored ChatGPT sign-in, or the Claude Code route off, not installed or signed out) is skipped: the fallback takes the run when the first route has none, and a fallback without one is never used. So a slot that names a GPT and a Claude model works with either subscription alone. With no usable route, a run's request fails with `409 slot_unavailable`, naming each route and why; a goal waits until one is signed in. A route with `stop_at_percent` or less left isn't used. A slot never moves to an API key or to another account.

`biv setup` fills the slots on a Biv Core that has none, and keeps slots that are set. It sets thirteen: `plan` and `work`, the slots of Biv's plan and work runs, and `review`, `light`, `consult`, `engineering`, `frontend`, `design`, `repair`, `documents`, `research`, `explore` and `visual-check`, which Biv names for longer work. Each pairs a Claude and a GPT model, with `switch_at_percent` 20 and `stop_at_percent` 3.

`biv-core models slots` prints the slots as JSON. `biv-core models slots set` replaces the whole set with JSON read from standard input. This example sets three slots with the models setup chooses for them:

```sh
biv-core models slots set <<'EOF'
{"slots": [
  {"name": "plan",
   "primary": {"provider": "anthropic", "auth": "oauth", "model": "claude-opus-5-6", "effort": "xhigh"},
   "fallback": {"provider": "openai", "auth": "oauth", "model": "gpt-6.3-astra", "effort": "xhigh"},
   "switch_at_percent": 20, "stop_at_percent": 3},
  {"name": "work",
   "primary": {"provider": "openai", "auth": "oauth", "model": "gpt-6.2-sol", "effort": "xhigh"},
   "fallback": {"provider": "anthropic", "auth": "oauth", "model": "claude-sonnet-5-6", "effort": "xhigh"},
   "switch_at_percent": 20, "stop_at_percent": 3},
  {"name": "frontend",
   "primary": {"provider": "anthropic", "auth": "oauth", "model": "claude-opus-5-6", "effort": "xhigh"},
   "fallback": {"provider": "openai", "auth": "oauth", "model": "gpt-6.2-sol", "effort": "xhigh"},
   "switch_at_percent": 20, "stop_at_percent": 3}
]}
EOF
```

`effort` and `fallback` are optional. You can have up to 16 slots, and a name is up to 32 lowercase letters, digits, `-` and `_`, starting with a letter. Biv Core only knows the names; the client decides what each one is for. See [Fresh model catalogs](docs/model-catalog.md#model-slots).

Since `set` replaces the whole set, change one slot by printing the set, editing it and setting it back:

```sh
biv-core models slots > slots.json
# edit slots.json, then:
biv-core models slots set < slots.json
```

## How clients connect

Each client connects through the private socket with its own capability: the grants it holds (read, submit, write, run commands, memory and so on) and the folders it may work in. Biv's own capability, which setup writes, covers every folder; another client works only in the folders it was registered for. A capability lasts at most 30 days. In its last seven days, the next start of Biv or `biv setup` renews Biv's own. See the [core and client contract](docs/core-contract.md) and [shared runtime](docs/shared-runtime.md).

## Security

[SECURITY.md](SECURITY.md) has the details and how to report a problem.

Tools run on your Mac with the grants a client holds, and there is no operating-system sandbox. Biv Core also reads each model tool call before it runs:

| | What it covers |
|---|---|
| **Always refused** | a recursive `rm` or a `find -delete` of `/`, your home folder, a folder directly inside it or a top-level system folder; erasing a disk; `sudo`, `su` and `doas`; a force push; shutting down or rebooting; deleting keychain items or printing a keychain password with `security`; a command that names Biv Core's own credentials or control folder; `/` as a model's workspace (`409 workspace_too_broad`) |
| **Asked once** under `approval_policy: "guarded"` | a recursive delete of what git cannot bring back, or any delete outside the workspace; throwing away uncommitted changes; overwriting files outside the workspace or changing their permissions; changing a shell startup file or scheduling a job; `git push`, publishing a package, an image or a release, and deploys; sending data out (a request with a body, a pull request or issue change, mail); reading or changing credential files; a script downloaded straight into a shell |
| **Run, then journaled** | reaching the network, installing software, a new file outside the workspace, local git changes, a process kept running, a script it cannot see into |
| **Not seen** | what a script, a `make` or `npm run` target, or an inline program such as `python -c` does inside |

- Under `guarded`, an asked call waits once for a decision bound to that call, and nothing runs if what it acts on changes after approval. Work no one attends (`unattended: true`) and work an agent client submits never wait for an approval: a dangerous call comes back refused as `needs_owner`, and the run goes on. Every call Biv Core classifies is journaled as `action_classified`. See [Per-action decisions](docs/action-approvals.md#guarded-actions).
- A model's file tools never read or write Biv Core's data folder, even inside a workspace.
- These checks read only a call's shape: the command and the paths it names, including text a model types into a running shell. They catch a model's mistakes; they are not a security boundary.
- Any program running as your user that can read the data folder can act as its administrator. The socket keeps clients apart, not users.
- Credentials are stored with AES-GCM encryption under a key file in the data folder.

## Documentation

Korean translations ship for [README.ko.md](../README.ko.md) and [core/README.ko.md](README.ko.md); the technical guides under docs/ are in English.

- **Start:** [Operations](docs/operations.md) · [Core and client contract](docs/core-contract.md) · [Shared runtime and client authority](docs/shared-runtime.md)
- **Accounts and models:** [Authentication](docs/auth-control.md) · [Models and limits](docs/models.md) · [Fresh model catalogs](docs/model-catalog.md) · [Recovery and OAuth refresh](docs/recovery.md)
- **Runs:** [Context and compaction](docs/context-management.md) · [Runtime instructions and processes](docs/runtime-control.md) · [Goals](docs/goal-driver.md) · [Intents](docs/intents.md) · [Delegated runs and teams](docs/delegation.md) · [Task graphs](docs/graphs.md) · [Follow-up queue](docs/follow-up-queue.md) · [Forks](docs/forks.md) · [Session export](docs/session-export.md) · [Session labels](docs/session-labels.md) · [Questions](docs/questions.md) · [Proposal reports](docs/proposals.md) · [Per-action decisions](docs/action-approvals.md) · [Review and acceptance](docs/review.md)
- **Tools:** [Research](docs/research.md) · [Code intelligence](docs/code-intelligence.md) · [LSP edits](docs/lsp-edits.md) · [Skills](docs/skills.md) · [Memory](docs/memory.md) · [Model inputs](docs/model-inputs.md) · [Drafts and editors](docs/drafts-editor.md) · [Private terminal input](docs/secret-inputs.md) · [Outside tools and spending](docs/extensions.md)
- **Watching:** [Usage and machine observations](docs/observations.md) · [Diagnostics](docs/diagnostics.md) · [Remote cores over SSH](docs/remote.md)

## Build from source

```sh
git clone https://github.com/bivlabs/biv
cd biv/core
GOWORK=off go test -race -shuffle=on -count=1 -timeout 20m $(go list ./... | grep -v '/internal/core$')
GOWORK=off go test -race -shuffle=on -count=1 -timeout 20m -run '^Test[A-G]' ./internal/core/
GOWORK=off go test -race -shuffle=on -count=1 -timeout 20m -run '^(Test[^A-G]|Example|Fuzz)' ./internal/core/
GOWORK=off go vet ./...
gofmt -l .
GOWORK=off go build -o bin/biv-core ./cmd/biv-core
```

The tests run as three commands so that no test binary nears the 20-minute limit; together they cover every test. CI runs the same checks on macOS.

## License and contributing

Biv Core is licensed under the [Apache License 2.0](LICENSE.md). Copyright (c) 2026 DoYeon Kim. Commercial use, modification and redistribution are permitted under the license's terms. Third-party components keep their own licenses, listed with the PDFium and H.265 notices in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).

The project takes issues, not pull requests; see [CONTRIBUTING.md](CONTRIBUTING.md). Please report security problems privately, as [SECURITY.md](SECURITY.md) describes.

Biv Core is an independent project, not affiliated with OpenAI or Anthropic. ChatGPT and Codex are trademarks of OpenAI; Claude and Claude Code are trademarks of Anthropic.
