# CLI contract for programs

Other agents and scripts call Biv from a shell. A mode another program uses
is a contract only once its output format, exit codes and question handling are
fixed; this page fixes them. Human text output stays the default.

## One-off requests: `biv -p`

`biv -p` runs one unattended request in the current folder and returns its
receipt. Connection flags come first; without `--core-socket` it uses the
registered Biv Core.

```sh
biv -p --json 'Summarize what changed since yesterday'
biv status
biv help
```

`biv status` lists runs, and `biv help` lists every command
([command discovery](commands.md)).

- The prompt is the one argument, or standard input when there is no argument
  and standard input is not a terminal: at most 1 MiB, not blank. Standard input
  is read only for the prompt, before the run.
- Without an output flag, the receipt's report is printed as text. `--json`
  prints the receipt as one JSON object. From a Biv Core that offers it, the
  receipt's `usage` splits the run's reported tokens into `lead`, `helpers`
  and `other` work with their `total`, and says `billing: "unmeasured"`; the
  plan's estimated share stays whole in `plan_use`, because the plan is read
  only around the lead turn. The split is in the JSON only; the text output
  does not show it. `biv usage --days N` reads the same split per day and per
  conversation.
- `--stream-json` (not with `--json`) prints this run's own Biv Core
  notifications as they arrive, one JSON-RPC 2.0 message per line
  (`{"jsonrpc":"2.0","method":"item/started","params":{"seq":12,...}}`), in
  increasing `seq` and never twice, then the receipt exactly as `--json` prints
  it, the only line without `"method"`. These are not the event records of
  `--output stream-json`. The stream is a report only: nothing is read back
  from it; a question is answered with `biv answer` and the run continued with
  `biv -p --resume`. If records were lost on a reconnection or standard output
  cannot be written, Biv exits 1 without the receipt line.
- `--image PATH` attaches a picture; repeatable, at most eight, not with
  `--resume`. Each is a PNG, JPEG, GIF or WebP file of at most 25 MiB, at most
  16,000 pixels on a side and 50 million pixels; an animated GIF or WebP is
  refused. A picture beyond 6 MiB, 8,000 pixels on a side or 20 million pixels,
  a rotated JPEG, a GIF or a WebP is scaled down or re-encoded to fit. A refused
  picture exits 2 before Biv connects; a file that cannot be opened exits 1. An
  engine that cannot receive pictures exits 1 before a conversation starts.
- `-c` continues the newest conversation in this folder as a new conversation
  linked to it; if its last run has not settled, Biv exits 1 and names the run
  to resume.
- `--resume` (`-r`) continues a held run, the newest in this folder or the run
  ID given as the argument, and prints its receipt.
- `--name TEXT` names the run and `--came-from TEXT` says where it came from,
  such as `cron`; not with `--resume`. Each is 1 to 120 characters on one line,
  with no space at either end and no control character. They are kept with the
  conversation for the person and for scripts, never shown to the model, and
  never change; the name is the conversation's title until the person renames
  it. `biv sessions list` finds runs by them.
- `--request-id ID` (letters, digits, `_` and `-`, at most 80) keys the
  request, so a program can send it again after a lost answer: the same ID
  with the same prompt and flags starts nothing new and prints the first run's
  receipt. Not with `-c`, `--resume` or `--image`.
- `--tools NAME[,NAME...]` offers this request, and every helper it starts,
  only the named tools; `--no-tools` offers none, so Biv answers from what it
  knows. Not together and not with `--resume`; the next request has every tool
  again. A name is a built-in tool such as `read_file`, `list_files` or
  `run_command`, an outside tool as `mcp__<service>__<tool>`, `search_web`
  (which also stands for the route's own web search) or `image_generation`
  (the route's own pictures); at most 64, each once, comma-separated, and
  `--tools` may repeat. A call to a tool that was not offered is refused. A
  named tool the request was never offered, such as an outside tool its
  service did not list or a tool the request's access does not include, is
  listed in the receipt's `tools_not_offered`, and the text output ends with
  one line naming them.
- `--no-keep` removes the conversation the request started once it ends; it
  can be brought back for 7 days. Not with `--resume`.

`-p` exits with the receipt's outcome, not with the table under Exit codes:
`done` 0, `failed` 1, `needs_answer` 2, `needs_owner` 3, `limit` 4,
`sign_in_required` 5, `empty` 6, `denied` 7, `cancelled` 130. Invalid input
exits 2 without a receipt, and an error without a receipt, such as a lost
connection, exits 1; the receipt's `outcome` decides. An interrupt (Ctrl+C)
stops the run, and its receipt reads `cancelled`. A `--name` or `--came-from`
that breaks the rule above, or a malformed `--request-id`, is invalid input
(exit 2) and nothing is sent. An ID sent again with another prompt, name or
came-from is refused by Biv Core without a receipt (exit 1); the first run
keeps its name. A `--tools` name that is not a tool name or is given twice,
more than 64 names, or `--tools` with `--no-tools` is invalid input (exit 2)
and nothing is sent; a name Biv Core does not know is refused without a
receipt (exit 1).

## Direct work and plan-only requests

`biv run` works on the task directly, on the selected route or model slot. It does not start a
relay or request whole-workspace evidence. Delegation is optional: the default
budget is four descendants and 128 turns shared across them. `--max-tasks 0`
disables children; an explicit `--task-turns 0` supplies no shared turn pool.
A run that may delegate reads
`GET /v1/models/slots` and lists `build` and the work slots the engine sets as
`task_model_slots`, with guidance naming them; if they cannot be read, it says
so and its children use the run's model.
The CLI identifies its input as program input, not a human instruction.
With no `--approval-policy`, it sends
`approval_policy: guarded` with `unattended: true`: no one attends a command-line
run, so a call the engine classifies as dangerous is refused with `needs_owner`
and the run goes on. An explicit `--approval-policy` is kept.

Use `run --plan` to get a plan without implementation:

```sh
biv run --plan --model-slot build --prompt "Plan the schema migration" --output json
```

The run keeps the selected route, requests neither file nor memory writes,
and returns the plan in its answer. It may run commands only to establish
necessary facts, not to execute the plan. Use `--allow-exec=false` to prohibit
commands entirely. `plan` and `run --from-plan` retain their contracts.

## Output: `--output text|json|stream-json`

`biv run`, `biv plan` and `biv attach` accept `--output`.

- `text` (default): unchanged. `run`/`plan` print the run receipt, then every
  engine event, one complete JSON object per line. `attach` prints the events.
  With `runtime.completion-audit.v1`, a run whose completion audit has
  findings also writes one line to stderr:
  `audit · 1 unbacked claim · 1 new TODO`. Stdout stays JSON lines.
- `stream-json`: the engine's events as received, one JSON object per line,
  then one final line `{"kind":"result",...}`. The receipt is not printed.
- `json`: only that final result object.

With `json` and `stream-json`, Biv reads the run from its first event,
because the result covers the whole run; `attach --after N` still prints only
events after `N`. `--detach` prints the receipt, so it is accepted only with
`--output text`.

### The result object

```json
{"kind":"result","run_id":"run_1","session_id":"session_1","state":"completed",
 "sequence":9,"answer":"Tests pass; I changed parse.go.","questions":[],
 "usage":{"events":2,"total_input_tokens":1500,"ordinary_input_tokens":1200,
          "cache_read_tokens":300,"cache_write_tokens":0,"output_tokens":420}}
```

- `state`: the run's state (`completed`, `failed`, `cancelled`,
  `interrupted`), or `needs_answer` when Biv stopped at a pending question.
- `answer`: the last assistant message without tool calls; empty when the run
  produced none. A Plan plan block stays inside it, as the engine recorded it.
- `questions`: pending questions, each with `id`, `title`, `prompt`,
  `options` (`id`, `label`, `description`), `multi_select`, `required`,
  `requested_sequence` and `sha256`. Empty unless `state` is `needs_answer`.
- `usage`: the sum of the normalized counters of every `usage` event of the run
  (generation, compaction and failed attempts), with `events` counting them. A
  counter is `null` when any usage event did not report it or the run has no
  usage event; `null` is unknown, never zero.
- `error` and `failure`: on a run that did not complete, the engine's error
  text and its complete `failure` record (`runtime.run-failure.v1`: `category`,
  `reason`, `effects`, `limit` and the other fields), when the engine has one.
- `audit`: the run's `completion_audit` record as the engine wrote it
  (`findings`, `problems` and any field this client does not know), with
  `runtime.completion-audit.v1`; absent when the run journaled none.

Not in the result: a list of changed files (the engine exposes only the
`effects` counts of a failed run; `biv review` observes workspace changes)
and out-of-intent proposals (they become a record only through
`biv proposals collect RUN`, which writes; the result never writes). A
finished goal's result does record them; see [Proposal inbox](#proposal-inbox).

## Questions: `--questions wait|return`

- `return` (default with `json` and `stream-json`): when the run records a
  `question_requested` that is still pending, Biv prints the result with
  state `needs_answer` and that question, exits 7, and disconnects. The run
  keeps waiting; closing a client never answers or skips.
  A replayed question that was already answered, skipped or expired is passed.
- `wait` (default with `text`): keep following until the run ends, as before.
  Another process may answer meanwhile.

Answer and follow again:

```sh
biv answer RUN --question ID [--choice ID]... [--text TEXT] [--skip] [--output json]
biv attach RUN --output json
```

`biv answer` reads `GET /v1/runs/{id}/questions` for the question's
`requested_sequence` and `sha256` and posts `POST /v1/runs/{id}/answers`
([Biv Core questions](https://github.com/bivlabs/biv/blob/main/core/docs/questions.md)). Choices must belong
to the question, a single-choice question takes one, and `--skip` is refused
for a required question before anything is sent (exit 2). The default request
ID is derived from the run, the question and the answer, so an identical retry
is the same request and returns the committed event again; a different answer
to an answered question is refused by the engine (exit 5). `--request-id`
overrides it. Text output prints the committed `question_answered` event;
`--output json` prints
`{"kind":"answer","run_id","question_id","state":"answered|skipped","requested_sequence","sequence","request_id"}`.

## Code map: `--code-map`

On `run` and `plan`: on when the engine advertises
`runtime.code-map.v1` (the request sets `code_map` and adds the code-map
instructions), off otherwise. `--code-map=false` turns it off; an explicit
`--code-map` on an engine without the feature exits 4.

## Browser: `--browser`

Without `--browser`, `run` and `plan` take the default selection
(`protocol.ApplyBrowserDefaults`, [client interface](client-interface.md#shared-application-policy)).
Plan gets `search` and `fresh`. Work also gets `local`, plus `dev` with
`--allow-exec` (the default for `run`). The browser instructions are added
for that selection. `biv plan --compare-run` takes no default.

`--browser MODE` (repeatable: `search`, `fresh`, `local`, `dev`) replaces the
default with exactly those modes. `--browser-limit` (default 8, at most 16)
counts page opens, reads and searches; snapshots, screenshots, actions and
checks on an open page do not count. `dev` opens the dev server the Work run
starts (`process_start`) on 127.0.0.1 or localhost. It needs `biv run` with
`--allow-exec`, otherwise the command exits 2 before anything is sent.
Logged-in profiles are refused (`ErrBrowserProfileExcluded`, exit 2).

## Processes after the run

`run` and `plan` are one-shot, including with `--detach`: the request sets
`end_processes_with_run`, and the engine stops the run's processes when the
run ends, except those started with `keep`. A dev server a Work run started
for itself therefore does not hold its port afterwards. Requests from the
terminal screen do not carry the flag.

## Light Plan

`biv plan` from the CLI uses Plan's agent instructions
(`protocol.AgentPlanInstructions`, or `protocol.AgentInvestigationInstructions`
when investigation commands are on): the run confirms the intent in one or two
sentences, names its assumptions, researches, and asks through `ask_user` only
when something blocks the task. The terminal screen has no Plan mode.

## Proposal inbox

The out-of-intent proposals a workspace's runs recorded are grouped into one inbox per workspace. Each entry
has a stable `key`, a `count` of the times the idea came up and a `state`:
`recorded`, then `in_report` once a report has named it, then the user's
`chosen` or `left`.

```sh
biv proposals inbox [--output text|json]
biv proposals choose KEY
biv proposals leave KEY
```

- `inbox` reads the current directory's workspace. Text prints one line per
  entry, newest first: state, count, title and key. `json` prints the engine's
  inbox unchanged.
- `choose` and `leave` read the entry's current state, then post that state as
  `from` with the user's decision (`POST /v1/proposals/state`). The request ID
  is derived from the workspace, key and both states, so an uncertain retry is
  the same request and returns the original receipt. They print the receipt.
  A key not in the inbox exits 2. A state that changed in between (HTTP 409),
  an unknown key (404) or a change from a final state (400) is refused (exit 5).

`biv goal result GOAL` on a goal that has ended (`complete`, `stopped` or
`incomplete`) is where a relay's work ends: it records the proposals of the
goal's runs that carry a block (`proposals collect`, which is idempotent), reads
the inbox, moves its `recorded` entries to `in_report` and names them in
`inbox`:

```json
"inbox":{"line":"ideas inbox: 3 new · CSV export ×2 · Dark theme · Offline mode",
         "entries":[...]}
```

`line` gives the count and the three titles seen most often. When there is
nothing new, `inbox` is `{}`. Any inbox failure leaves out `line` and says why in
`inbox.error`; it never fails the result or changes its exit code.

## Memory on runs

`run` and `plan` read all memory by default; `--memory user|workspace|all|off`
changes it, and `off` sends no memory scope. Memory is written only with
`--allow-memory-write` (Work). `run --from-plan` marks a Work with a memory
scope with the `plan_agreement` memory gate, and Biv Core restates the agreement
on that Work's first model request. See [runtime controls](runtime-controls.md#memory-on-every-run).

## Memory extraction

One command extracts what a session said since its last extraction
([memory policy](memory-policy.md#extraction-and-its-triggers)).

```sh
biv memory extract [--session ID] [--workspace DIR] [--output text|json]
```

- `--session` defaults to the workspace's newest session; `--workspace` to the
  current directory.
- Biv starts one tool-less Plan run (`max_turns` 1) whose reply is a
  version-2 proposal, waits for it, then asks the engine to decide it
  (`POST /v1/memory/proposals`). The extraction position moves only when that
  decision succeeds.
- `text` prints the notice line (`memory +1 · corrected 1`, or `memory: no
  change`), then one line per change: its status (`adopted`, `held`,
  `unresolved`, `rejected`), its name, and for a rejection the reason, rule and
  detail (`rejected add: secret_in_quote (C5) point at a span without the
  secret value`). Nothing new prints `memory: nothing new in session ID`.
- `json` prints `workspace`, `session_id`, `from` and `through` (`run_id`,
  `sequence`), `events`, `run_id`, the engine's `decision` unchanged and the
  `memory` counts (`added`, `corrected`, `retracted`, `unresolved`,
  `presumed`, and `identity` when an identity change was adopted).
- A rejected change does not fail the command (exit 0) and is not retried by
  extracting the same span again. An extraction run that ends failed, cancelled
  or interrupted exits 6; a reply the engine refuses (HTTP 400) exits 5. In
  both cases the span stays for the next attempt.

## Forgetting and erasure

See [memory policy](memory-policy.md#forgetting-restoring-and-full-erasure).

```sh
biv memory forget [--workspace DIR] SCOPE NAME
biv memory restore [--workspace DIR] SCOPE NAME
biv memory erase [--workspace DIR] SCOPE NAME
```

- `SCOPE` is `user` or `workspace`; `NAME` names a typed record or a forget
  mark. `--workspace` defaults to the current directory.
- `forget` retracts the record at its current revision with the forgotten
  mark; `restore` brings back its last text, or lifts a forget mark. Both print
  the engine's result (`entry`, and `notice` when one was queued) as JSON.
- `erase` prints the erasure scope as JSON and erases nothing; stderr says so.
  A full erasure is confirmed only on the Biv screen.
- An unknown name or a refused change, such as forgetting a record already
  forgotten, exits 5.

## Setup: `biv setup`

`biv setup [--biv-core PATH] [--data-dir DIR] [--no-input]` connects Biv
to Biv Core and is safe to run again ([shared runtime](shared-runtime.md)). It
finds Biv Core next to `biv`, then on PATH; with none, or one without
`runtime.client-setup.v1`, it prints the install line and exits 4. A setup
Biv Core refuses shows its reason: Biv Core's last stderr line, with anything
that looks like a key hidden. In a
terminal it then asks once, in the display language, whether to sign in to
ChatGPT now when ChatGPT is not signed in (Enter signs in, the recommended
answer; `n` leaves it for later), and, when Claude Code is installed but its
route is off, shows the terms and turns the route on with one `y` (Enter leaves
it off; accepting the terms is never recommended). With `--no-input`, or without a
terminal, it only connects and asks nothing. Either way, when Claude Code is
missing, it prints where to install it, and when it is too old for the slots'
Claude models, the command that updates it ([authentication](auth.md)). It ends
with a summary: Biv Core's
path and version, when the connection ends, the skill pack, ChatGPT, Claude
Code, then `Run biv`; a row with something left to do says
so, such as `not signed in · biv setup`. A Biv Core busy with running work
exits 5.

For the default data folder, setup also asks Biv Core to start when you log
in to the Mac, so reminders and later jobs run while Biv is closed. It says so
once, when it turns this on. `biv setup --login-start off` turns it off and
later setups keep it off; `--login-start on` turns it back on. `--json`
reports `details.login_start` as `on`, `off` or `unavailable`; it never
changes the exit code. A `--data-dir` other than the default never starts
at login.

On an engine that sets no model slots, setup fills Biv's recommended slots
without asking; the engine never uses a slot route with no usable sign-in.
Multi-step execution runs on fast, economical models, and hard engineering,
repair, design, review and checks on the strongest; every slot falls back to
the other provider, so one subscription is enough. Slots that are set are kept.
`--json` reports
`details.slots` as `configured`, `retained`, `not_configured`, `refused` or
`unchecked`. `biv models slots` lists them and `biv models slots set` replaces
them.

## Model presets: `biv models`

`biv models slots` and `biv models default` print the engine's model slots and
pinned default model as the engine's own JSON. `biv models slots set` and
`biv models default set` replace them with the JSON document piped on stdin
(the form the read prints; a terminal on stdin is refused, and a document that
does not parse is refused without being printed back). The engine decides what
is valid: a refusal, such as an API-key route chosen as a slot or as the
default, exits 5 with the engine's error code. The commands never read a key
or a sign-in.

## Claude Code route: `biv auth claude-code`

`biv auth claude-code status|enable --accept-terms|disable` prints the
engine's Claude Code route as JSON, for other agents. `enable` without
`--accept-terms` prints the terms notice and link on stderr, changes nothing
and exits refused. See [authentication](auth.md).

## Import: `biv import FILE`

`biv import FILE [--workspace DIR]` sends a session exported as jsonl
(the form the screen's `/export` writes when Biv Core offers no readable
export; at most 16 MiB) to the engine as a new session of the workspace (default: the current directory). It prints
the new session's ID on stdout, for the program that continues it, and
`imported FILE · N messages` on stderr, with the provider records dropped and
the images not imported when they are not zero. A file the engine refuses fails
with the engine's line, such as `line 10: not a JSON object`.

## Named runs: `biv sessions list`

`biv sessions list [--workspace DIR] [--name TEXT] [--came-from TEXT]` prints
the conversations of the workspace (default: the current directory) as one
JSON array, newest first, each with its `id`, `title`, `turns`, `last_state`,
times and, when `biv -p` gave them, `name` and `origin`. `--name` and
`--came-from` keep only the runs given exactly that name or origin; both
together keep the runs that match both. It reads over the same connection as
`biv -p`. A filter that breaks the rule of `--name` exits 2 before anything is
sent; a Biv that is not set up exits 3; an engine that does not know the
filters refuses them (exit 1).

## Diagnostics: `biv diagnostics RUN`

`biv diagnostics RUN [--out DIR] [--json]` saves one finished run's diagnostics as a JSON
file to attach to a report: the run's state and failure, its log (one line per
journal event, from a fixed list of fields such as the state, the failure
reason and action, the tool name and the context size), the masked provider
error bodies kept for that run, and its input size. Only that run's data goes
in; another run's or conversation's data, message text, tool arguments and
outputs, file contents and memory never do. The home folder is shortened to `~`
and secret-shaped values become `[secret]`, and `masked` counts both; the
oldest log lines are left out (`log_dropped`) to keep the file within 768 KiB.
The file `biv-diagnostics-RUN-*.json` is created with permissions 0600 in
`--out DIR`, or by default in the folder the screen's `/export` saves to, and
its path is printed on stdout; Biv sends it nowhere. With `--json` the file is
still saved, and stdout is the same bundle as one JSON value and nothing else,
for a script to read. The error bodies are the
owner's, so the command needs the management capability: the registered one,
or `--management-capability-file` with `--core-socket`. A run that is still
running or waiting on an answer, an unknown run, or a capability without
`manage` is refused with the engine's line (exit 1); an engine without
`run_diagnostics` fails with `this Biv version cannot collect run diagnostics;
update Biv and try again` (exit 4).

## Reminders: `biv reminders`

`biv reminders --session ID [--since TIME]` prints, as one JSON line, what the
reminders of conversation ID did after the person's own last turn in it, or
after `--since` (an RFC 3339 time), whichever is later. It is the
`thread/reminders` result the screen's note on return reads: `through` is the
engine's time of the read, the `--since` of the next one, and `fired` lists
one row per due reminder, oldest first. `outcome` tells when the reminder ran
(`held`, `not_run`, `late`, `ran`), and `run_failed: true` tells how its run
ended: it started and then failed. `reason` says why a reminder did not run or
why its run failed. A row with `repeats` stands for a failure that happened
that many due times in a row for the same reason; a row with
`recovered_after` ran after that many due times in a row failed. The rows
those counts stand for are left out. The command only reads: the place the
screen keeps of the note it last showed does not move. It uses the registered
task connection, or `--core-socket` with `--capability-file`. A malformed ID or
time is a usage error (exit 2), Biv not set up exits 3, and an engine without
`reminder_note` fails with `this Biv version cannot read what reminders did;
update Biv and try again` (exit 4).

## The screen: `biv`, `-c`, `-r`, `--session`

With no command, `biv` opens the workspace's TUI on its newest session, or on
a new one when the folder has none; it needs a terminal.
`-c` (`--continue`) does the same and is kept for scripts, `-r` (`--resume`) opens the
list of this folder's sessions to pick one (Ctrl+N there starts a new one and
Esc leaves Biv; with no earlier session the new one starts, and one line says
so), and `--session ID` opens that session. At
most one of the three is taken, and none with a command; such a line is a
usage error (exit 2). `biv -h` lists them.

## Exit codes

| Code | Meaning |
|------|---------|
| 0 | The run completed, or the command succeeded |
| 1 | Any other error, such as an unreadable engine response |
| 2 | Usage error: invalid command, flag or request |
| 3 | The runtime is not reachable or nothing was run (connection, start, key, HTTP 5xx), or Biv is not set up (`not set up · run biv setup`) |
| 4 | The engine lacks a needed feature (HTTP 501 or an unadvertised feature), or `biv setup` found no Biv Core that can set Biv up |
| 5 | The engine refused the request (HTTP 4xx, including 429 `client_run_limit` and `client_quota_floor`), or Biv Core is busy with running work during `biv setup` |
| 6 | The run ended failed, cancelled or interrupted |
| 7 | The run waits on a question (`--questions return`) |

With `json` and `stream-json`, codes 6 and 7 come after the result line; the
error text goes to stderr.
