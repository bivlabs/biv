# Biv Core operations

The CLI is a client of an independent core process. It renders JSON, not a
visual TUI. Build from the repository root with Go 1.26 or newer:

```sh
go build -o bin/biv-core ./cmd/biv-core
./bin/biv-core init
./bin/biv-core start
./bin/biv-core health
```

The default data directory is `~/.biv/core`. Override it with
`biv-core --data-dir /absolute/private/directory COMMAND`. The directory must
have mode 0700; the socket and credential records are private.
When your home folder is named as the workspace, that workspace's own `.biv`
is Biv's folder: a batch move may make `~/.biv/.biv-staging`, and the engine
reads `~/.biv/hooks.json` as that workspace's hooks. Both names are reserved
at the top of `~/.biv`.
Core startup is explicit, with one exception: `biv setup` turns on a single
per-user launch agent (`~/Library/LaunchAgents/dev.biv.core.plist`) for the
default data directory. At login it runs `biv-core --data-dir D start` once,
with its output in `D/login-start.log`; it never restarts the engine.
`biv-core login-start on|off|status --json` manages it, `on` only for the
default data directory, and `biv setup --login-start off` turns it off for good.
`biv setup` also runs `biv-core deps fetch --json`, which fetches the pinned
browser and tool runners this computer is missing and lists the ones it
fetched under `downloaded`; `deps fetch --json --check` takes the same steps
without downloading and reports `missing` for each one the fetch would download.

The engine runs with the same environment whatever started it: an install, a
terminal, the login item or the Biv that noticed an update. It keeps `USER`,
`LOGNAME`, `SHELL`, `TMPDIR`, `SSH_AUTH_SOCK` and `__CF_USER_TEXT_ENCODING`,
sets `HOME` and `LC_CTYPE=UTF-8`, and carries nothing else. Its `PATH` holds
these folders in this order: `~/.biv/bin`, `~/.local/bin`,
`/opt/homebrew/bin`, `/opt/homebrew/sbin`, the folders `/etc/paths` and the
files in `/etc/paths.d` name, then `~/go/bin`, `~/.cargo/bin` and `~/.bun/bin`.
A folder that does not exist yet is there too, so a tool installed while the
engine runs is found without starting it again. Claude Code is looked for in
more places ([contract](core-contract.md)).
Commands in a conversation and `!` commands are looked for there, after the
workspace's own `.venv/bin`, `venv/bin` and `node_modules/.bin`. Nothing
exported in a terminal reaches the engine: not a proxy (provider requests go
out directly), a key or token, a language or `TZ` (reminders use this
computer's time zone), and not a folder that only a shell start-up file adds
to `PATH`. A conversation started from Biv's screen, and a `biv run` or
`biv plan` that allows commands, send their terminal's `PATH`: that work looks
for commands there instead, so a folder a shell start-up file adds is found.
Reminders and other work nobody attends use the engine's own.

The CLI acts with this instance's administration key, which only your user
account can read.

## Offline storage administration

Select the instance explicitly. Storage commands never stop an engine, use
its operator key or contact its socket. Stop it yourself before migration.

```sh
biv-core --data-dir "$D" storage status
biv-core --data-dir "$D" storage migrate --dry-run --backup-dir "$B"
biv-core --data-dir "$D" storage migrate --backup-dir "$B"
biv-core --data-dir "$D" storage verify
biv-core --data-dir "$D" storage restore-rehearsal --backup-dir "$B/$generation" --into "$R"
biv-core --data-dir "$D" storage rebuild-index
```

`status` reports the pointer, inactive generations, staging directories and
legacy sources. `migrate --dry-run` checks the eight stores and reports counts,
sizes, warnings and blockers without creating files. Backup and database space
figures are estimates, not reservations. If the directories share a volume,
compare the **total** estimate to its available space. Commands refuse busy
preparation or instance locks rather than waiting. Rehearsal needs neither lock.

`B` must be an absolute path outside the data directory with an existing
parent. Choose a new directory or an empty directory you own with mode 0700;
a link is not accepted. Migration makes `B/<generation>/manifest.json`
(paths, types, modes, sizes and SHA-256 hashes). It copies only the inventoried
memory, roster, quota, draft, skill, route, access and login files, plus
`runs/`, `goals/`, `queues/`, `processes/`, `recovery/`, `intents.jsonl`,
`proposal-inbox/` and `threads/reservations.jsonl` when present. Links are not
followed. **Protect the backup:** `auth-control/auth-state.json` contains the
HMAC key. It is copied but never printed. The vault, control keys, master
key, delivered tokens, browser profiles, editors, images, policies, language
servers and Keychain are not backed up. This is not a full instance backup.

Migration verifies the durable backup, imports `storage/.stage-<generation>/state.sqlite`,
compares it with the legacy stores, checks SQLite integrity, checkpoints and
rechecks the original files against the manifest. It renames the generation,
then atomically publishes the mode-0600 `storage-format` JSON pointer last.
Keep the reported backup path and manifest digest. A crash before publication
does not activate the generation. Retry with a **new empty backup directory**;
the next migration removes stale stages, not backups or legacy data. A complete
but unpublished generation is reported as inactive and retained. Migration
refuses an existing pointer. There is no rollback or delete command.

On startup the engine takes the instance lock and reads `storage-format`.
With a valid pointer, all eight stores use `storage/<generation>/state.sqlite`.
With no pointer, no completed generation, and all eight legacy sources missing,
the engine creates its private signing envelope and activates a new generation
through the same checked, pointer-last publication as migration. No backup is
needed for first use. An unpublished stage is not selected.

If any legacy source is present without a pointer, startup refuses before
readiness. Stop the instance, run `biv-core storage migrate --dry-run`, then
`biv-core storage migrate --backup-dir <dir>` against that profile. The access
signing key remains in `auth-control/auth-state.json`; the active engine never
updates or replaces the envelope. Do not delete it. Run, goal and queue
journals remain files. Offline route status and changes use the same SQL
generation under the instance lock. An invalid pointer, a generation without a
pointer, or a damaged or unsupported active database stops startup. Run
`biv-core storage status` against the selected directory; do not delete its
pointer to force a fallback.

The route setting is imported only from the route's working directory. A
generation made by a root-only migrator may lack a previously enabled route.
Check its status and explicitly enable it on the running instance if needed.
Startup never repairs SQL by replaying old JSON.

`storage verify` checks the active generation without changing the profile. It
resolves `storage-format`, checks the signing envelope, and opens a private
copy of `state.sqlite` (including any recovery pages) with the same pragma,
schema-version and integrity checks as startup. Failure of any check gives a
nonzero exit. The `legacy` field is informational: `none` means no legacy
source besides the signing envelope remains; `matches` means the legacy data
agrees with SQL; `differs` includes a `count` and a `diff` list. SQL writes
after migration can produce differences on a healthy profile and still exit
zero. An unreadable SQL store during comparison is an error, not a difference.

`restore-rehearsal` requires a **nonexistent** directory `R`
outside both the instance and backup. It checks the restored files against the
manifest and builds and compares `R/storage-rehearsal.sqlite`; it never
activates that copy. `rebuild-index` moves the disposable conversation index
and surviving sidecars to `index.sqlite.bad-<unix-nanos>` names for inspection.
The next serve rebuilds the index; no run journal is moved.

## Profile backup

```sh
biv-core --data-dir "$D" storage backup --to "$F"
```

`storage backup` writes one private file, `F/biv-backup-<time>-<random>.tar.gz`,
whether or not the engine is running. It takes the preparation lock without
waiting and never the instance lock, so it refuses only while a start,
`prepare` or migration is under way, and it needs an active generation.

`F` must be an absolute path outside the data directory with an existing
parent. A missing `F` is created with mode 0700; an existing one must be a
directory you own with mode 0700, not a link, and earlier backups may stay in
it. The file has mode 0600. It is written under a hidden `.partial` name,
reread and checked, then linked to its final name, so it never replaces a
file. The command prints `file`, `sha256` (of the whole file), `entries`,
`bytes`, `generation` and `cleared_secrets`.

The file is a gzip-compressed tar archive. Its first member, `manifest.json`,
records the format, creation time, source generation, schema versions and
excluded classes, and for every other member, in archive order, its path,
mode, size and SHA-256.

What goes in:

- `state.sqlite`: the active generation as one read transaction sees it
  (SQLite's `VACUUM INTO`), with the sign-in metadata rows removed. It must pass
  `PRAGMA integrity_check` before it is archived. Memory, settings, skills,
  drafts and the other SQL stores come with it.
- The run, goal, queue, process, recovery and proposal-inbox journals,
  `intents.jsonl`, `threads/reservations.jsonl` and `reminders/reminders.jsonl`,
  each cut after its last complete record.
- `images/`, `evidence-manifests/` and `policies/`, by final name; hidden
  temporary files are skipped.
- `ext/mcp.json` and `ext/hooks.json`, with every value a person types as a
  secret emptied: all text under a field named `env` or `environment`, and all
  text under any field whose name holds one of the words `header`, `headers`,
  `auth`, `authorization`, `token`, `secret`, `password`, `passwd`, `key`,
  `apikey`, `credential`, `credentials` or `cookie`. A name splits into words at
  every non-letter and at each change from a lower-case to an upper-case letter,
  in any case: `private_key`, `accessKey`, `authToken` and `X-Api-Key` are
  emptied, `author` and `keyboard` are not. The names stay; `cleared_secrets`
  counts the emptied values. A settings file that is not valid JSON stops the
  backup.

What never goes in: the vault and `master.key`, the signing envelope
(`auth-control/`), logins, client and operator keys (`control/`), browser
profiles, the computer program's connection files (`helper/`), the
subscription route's working directory,
installed plugin and runtime copies, `core.log`, caches, the conversation index,
sockets, locks, `storage-format`, other generations and legacy files. A link or
special file in a copied directory stops the backup.

Each store is copied consistently on its own: the database first, then the
files. A run active during the backup therefore looks interrupted after a
restore, as after a crash. After restoring, sign in again (`biv setup` also
pairs Biv again), type the emptied extension values again and sign in to sites
again. The file holds conversations and memory; keep it private.

## Profile restore

```sh
biv-core --data-dir "$D" storage restore --from "$F" [--check]
```

A backup file is trusted as much as the profile it came from, so restore only a
backup this Biv made.

`storage restore` brings back a file that `storage backup` wrote and prints a
receipt: `state` (`restored`, `nothing_to_do`, `refused`, `failed`, or `ready`
for `--check`), a refusal's `reason` (`damaged`, `newer`, `no_room` or `busy`),
`backup_created`, `running`, `counts` by kind and outcome, `items` (everything
brought back, kept or asked again), `retype_secrets`, `signed_in` and, when it
stopped the runtime, `restart` (`started` or `failed`). `--check` reports the
same refusals and whether the runtime is running and busy, changes nothing and
takes no lock.

Before anything stops, it reads the file: the manifest first, then every member
against it. Only the member paths a backup writes, regular files only, at most
1,048,576 members and 64 GiB; a member under `policies/` must be named by the
SHA-256 of its bytes. A damaged or altered file is refused (`damaged`), and so
is one in which a store the restore reads was written by a newer Biv Core
(`newer`); stores it does not read are left alone, older or newer. The free
space for unpacking the file and for a copy of the database is checked
(`no_room`). If the runtime answers, a running run or process refuses the
restore (`busy`), by the same count `prepare` uses before it replaces a
runtime; work that begins in the moment between that count and the stop is
stopped with the runtime, as in that replacement. Otherwise the runtime stops,
the restore runs with the instance and preparation locks held, and the runtime
starts again, also when the stop or the restore fails; an interrupted
`storage restore` finishes this way too.

The file is unpacked into a private scratch folder outside the data directory,
removed on every path. The stores the restore reads are migrated there; the
live profile is never migrated. What changed since the backup is decided by
value:

- Settings and skill choices, row by row: the language, default model, model
  slots (as one unit), default effort, plan switch, picture setting, plugin
  selection, spending limits, and each conversation's route, effort and plan
  switch. A row the profile lacks, or a skills document still at its first
  value, is brought back and marked `over_fresh`; an equal row is already here;
  a different row is kept.
- Site and app permissions and extension trust: only a decision that says no
  (`deny`, `declined`) is brought back. A decision that allows is not; it is
  counted as `asks_again`, and this computer asks again. A restore never grants.
- Memory, note by note: a note the profile has no record of is written again
  through the memory store; a note it has, forgotten or erased included, is
  kept.
- Files (journals, images, evidence manifests and the two extension settings
  files): a missing file is added under a hidden name and linked, so no file is
  replaced; a present file is kept unless it is equal. A policy goes in as
  `policy install` puts it, named by its digest with mode 0500. A conversation
  the removal record names stays removed; a damaged line in that record stops
  the restore, and only an unfinished last line is passed over.

Sign-ins, receipts, quota, drafts and uploads are never brought back, and a
live sign-in is left as it is. A setting put back to its default after the
backup cannot be told from one never set: it is brought back and named.
Choices setup made on a new computer, such as model slots, are kept.

Database changes go into a copy of the active database in a new generation;
publishing `storage-format` is the one commit point, and the previous
generation stays as an inactive folder. Until then the active database and the
pointer are unchanged, and an interrupted restore leaves at most added files;
running it again finishes. A run with nothing to bring back publishes nothing.
The conversation index catches up with added journals at the next start.

## Authentication

Each provider has separate `oauth` and `api-key` records. Logging into one mode
does not configure another mode. The core owns updates and token refresh.

```sh
./bin/biv-core auth login --provider openai
./bin/biv-core auth status
./bin/biv-core auth refresh --provider openai
./bin/biv-core claude-code enable --accept-terms
```

The Claude subscription has no Biv Core login: it runs only through your own
Claude Code. `claude-code enable` prints the terms notice and needs
`--accept-terms`; `claude-code status` shows the sign-in command for Claude
Code's folder. A running runtime applies the change to its next run.

The OpenAI login receives the browser's authorization response automatically
on localhost port 1455. The CLI
starts its callback listener before opening the browser, validates the returned
state, exchanges the code, and saves the credential. No code needs to be copied
into the terminal. Keep the command running until it reports `"saved":true`.
`--browser=false` prints the URL for manual opening but still waits for the local
callback; it does not switch to a pasted-code flow. A busy callback port fails
before the browser opens. Cancellation or the ten-minute login deadline closes
the listener.
The provider consent screen uses the inspected public client's identity;
Biv Core does not launch that client to perform model work.

For API keys, either paste into the terminal's hidden input or explicitly import
the provider's environment variable. Values are never accepted as CLI arguments:

```sh
./bin/biv-core auth set-key --provider openai
./bin/biv-core auth set-key --provider anthropic
./bin/biv-core auth set-key --provider openai --from-env
./bin/biv-core auth set-key --provider anthropic --from-env
./bin/biv-core auth logout --provider openai --auth oauth
```

`--from-env` reads `OPENAI_API_KEY` or `ANTHROPIC_API_KEY` in the invoking CLI,
then explicitly saves it. There is no implicit environment or billing fallback.
Interactive API-key input disables terminal echo with the OS `stty` tool.
Secrets are AES-GCM encrypted outside the repository with a random 32-byte vault
key kept in the vault's private key file (see below). Missing or inaccessible
credentials fail the run.
`auth status` checks record presence, not provider acceptance or token validity.
`auth refresh --provider NAME` explicitly rotates the selected OAuth credential,
persisting it through the same serialized owner used by automatic expiry/401
recovery. It does not return the token.

### Vault key file

`<data-dir>/credentials/master.key` holds the vault key: the 11-byte header
`Biv Core\0\1` and 32 random bytes, in a regular owner-only file with mode 0600
and one link. The engine creates it only for a vault with no key file and no
record, without touching the Keychain, and never replaces it. A damaged,
wrong-size or wrongly permitted file is an error, never a reason for a new key.
The file carries Time Machine's sticky exclusion, the
`com.apple.metadata:com_apple_backup_excludeItem` attribute `tmutil addexclusion`
sets. Anyone running as the same user can read the file, just as they could
read the Keychain item it replaces.

A vault created before the key file keeps its key in the login Keychain
(service `Biv credential vault v1`; the account is the SHA-256 hex of the
vault directory's resolved absolute path). The first load or save that holds
the vault lock moves it once:

1. read the item with `security find-generic-password ... -w`;
2. check that the key opens at least one existing record;
3. write the key file, then read it back and compare;
4. remove the item with
   `security delete-generic-password -s "Biv credential vault v1" -a ACCOUNT`.

Each Keychain command is bounded to 10 seconds. If a step before the removal
fails, the item stays, no key file remains and that read uses the Keychain key
as before. If only the removal fails, the read succeeds from the key file and
the engine writes one `biv-core:` line with the exact removal command to its
standard error (`core.log` for a started engine). Once the key file exists the
engine never runs `security` for that vault again, so it does not retry.

To confirm a migration without reading a secret:

```sh
dir="$HOME/.biv/core/credentials"
ls -l "$dir/master.key"        # -rw------- 1 USER ... 43 ... master.key
xattr -px com.apple.metadata:com_apple_backup_excludeItem "$dir/master.key"
account=$(cd "$dir" && pwd -P | tr -d '\n' | shasum -a 256 | cut -d' ' -f1)
security find-generic-password -s "Biv credential vault v1" -a "$account"
echo $?                          # 44: the legacy item is gone
grep 'legacy Keychain item remains' "$dir/../core.log"
```

An engine built before the key file finds no Keychain item for a migrated
vault. Its loads then fail as missing credentials, and it creates no key while
records exist; reinstalling a key-file engine restores access. If that older
engine saves into a vault with no records, it creates a Keychain key that a
key-file engine never reads.

## Submit and observe

Set `BIV_CORE_MODEL` to an actual model supported by the chosen account. Provider,
authentication mode and model are always explicit.

```sh
./bin/biv-core run --mode plan --provider openai --auth oauth --model "$BIV_CORE_MODEL" \
  --workspace "$PWD" --prompt 'Read go.mod and summarize the module.'

./bin/biv-core run --provider anthropic --auth api-key --model "$BIV_CORE_MODEL" \
  --workspace "$PWD" --prompt 'Make the agreed change and run its focused checks.' \
  --allow-write --allow-exec --detach
```

- `run --mode plan` selects the read-only v1 execution policy.
- `run` is also read-only unless grants are explicit.
- `--allow-write` permits built-in workspace file modification.
- `--allow-exec` permits trusted local commands. It is not an OS sandbox.
- `--detach` returns a run receipt immediately.
- `--request-id` allows safe retransmission of the same submission. Changed
  payloads with a previously used ID are rejected.
- `--session` continues a previous session using a new run ID. Workspace,
  provider, authentication mode and model must match that session. New grants
  are explicit; they are not inferred from previous output.
- `--prompt-stdin` reads the prompt from stdin instead of an argument.
- `--cache reuse` is the default. `--cache provider-default` omits runtime cache
  directives, not the provider's own automatic caching.
- `--retries 0..5` bounds safe same-route generation recovery (default 0).
  An incomplete stream before visible output is retried; partial output and
  unknown errors are not replayed.
- `--model-limits` fetches selected-route model metadata and enables preflight
  with known limits. Inspect it first with `models inspect`; unknown capacities
  still need an explicit window, and GPT OAuth still lacks preflight counting.
- `--max-tasks N --task-turns N` explicitly enables a shared descendant pool.
- `--memory user|workspace|all` opts into pinned references; work-only
  `--allow-memory-write` separately permits attributed revision-checked updates.

Use the ID and last event sequence from the receipt/output:

```sh
./bin/biv-core status
./bin/biv-core status "$RUN_ID"
./bin/biv-core attach "$RUN_ID"
./bin/biv-core attach --after "$LAST_SEQUENCE" "$RUN_ID"
./bin/biv-core cancel "$RUN_ID"
./bin/biv-core stop
```

Interrupting `attach` only disconnects that observer. `cancel` cancels the
identified run, including its command process group. `biv-core stop` explicitly
shuts down the core and cancels its active work.

Events are durably sequenced before being advertised. Restarting the core
restores completed records and marks unfinished runs `interrupted`. It never
automatically repeats a tool with an unknown outcome. Explicit session
continuation includes the unknown outcome for inspection.

## Runtime controls, teams and memory

`steer --request-id ID --text TEXT RUN` queues an instruction without cancelling
an in-flight provider request. Its receipt is admission, not execution. It is
adopted after the complete current tool batch. See [runtime control](runtime-control.md).

`process start --run-id RUN ...`, `process attach`, `process write` and
`process cancel` operate exec-authorized pipe sessions. Output cursors belong
to each observer; stdin has independent queued/written receipts. Processes may
outlive natural run completion, but not their deadline or explicit cancellation.
Core restart records interruption rather than reconnecting or respawning them.

`task spawn` and `task team` create ordinary durable runs. Their grants and
route cannot exceed/change the parent. Root reservations include completed or
failed descendants and are not automatically refunded. `task wait` distinguishes
failed children from successful ones; parent completion alone is not a team-wide
success claim. See [delegation](delegation.md).

`memory put|get|search|history|retract|list` manages user/workspace notes.
Updates require a current revision; stale writes conflict. No memory text or
source claim grants permission. Retraction is not deletion from past journals.
The ledger is private plaintext, separate from encrypted credentials.
See [memory](memory.md) for scope, bounds and pinned projection semantics.

## Cache reuse and measurements

Reuse sends a session-stable, opaque `prompt_cache_key` to OpenAI and
`cache_control: {"type":"ephemeral","ttl":"5m"}` to Anthropic, including their
OAuth routes. OpenAI breakpoint placement and retention stay at the selected
endpoint/model's defaults; Biv Core does not guess model capabilities to send
newer retention, explicit-breakpoint or prewarming options. Anthropic uses the
automatic moving breakpoint for growing conversation history.
On ChatGPT OAuth, reuse also sends the session-stable `session-id` affinity
header used by the official subscription client. API-key requests do not send
that header, and provider-default omits both affinity and cache-key directives.

System instructions and tool definitions are assembled once per run; successive
turns append history without adding run IDs, clocks or measurement metadata to
the prompt. Continuing a session reads current application/workspace instructions
and permission grants again. Legitimate changes are not hidden to preserve a
cache hit. The request event's separate system/tool digests expose such changes.

Use `usage.normalized`, not cross-provider sums of the old flat input counter.
Unknown counters are `null`, not free tokens. `model_metrics` reports call
duration and first visible text, not first token or pure server processing time.
Byte counts are exact core-input sizes, not token estimates or model capacity.
The default 4 MiB context guard measures system plus serialized messages and
tool definitions. `--context-bytes` can lower that byte ceiling.

Cache eligibility, routing, retention and accounting depend on the provider,
model and authentication route. A requested cache is not a guaranteed hit.
No background warming, price table or quota-savings claim is added. A cache
hit is not a latency improvement.

## Bounds and verification

Default limits are 12 model/tool turns and 900 seconds. `--max-turns`,
`--timeout` and `--max-tokens` expose the relevant limits; `--max-tokens 0`
uses the selected model's reported output maximum. The ChatGPT OAuth
endpoint does not accept `max_output_tokens`, so `--max-tokens` is not a hard
generation cap in that mode.

Context is bounded to 4 MiB by default. Native compaction is explicit with
`--compact` on session continuation, or automatic when `--compact-at-tokens`
is set. Without a token window that trigger uses the last reported context,
not a prediction of the next request.
`--context-window-tokens` enables fresh provider counting and automatic
compaction when input exceeds the caller's window minus `--max-tokens` and
`--context-margin-tokens`. It includes new prompts/tool results and rechecks
the compacted candidate before committing it. The window is explicit unless
`--model-limits` resolves verified metadata for that route. Claude counts remain estimates; GPT OAuth preflight is
unsupported and fails without an API-key fallback. Omit the window to retain
legacy behavior. See [context budgets and restart](context-management.md).
Individual text file reads/writes are bounded to 1 MiB. Search returns at most
100 lines and truncates oversized matching lines. Commands return their exit
code and up to 64 KiB of combined output after completion. Nonzero command exits
remain tool errors, not successful checks.

Run records contain prompts, model messages and tool outcomes in private local
storage. Provider credentials are stored separately and never emitted as events.

```sh
go test -race -shuffle=on -count=1 -timeout 20m ./...
go vet ./...
gofmt -l .
```

HTTP fixtures verify transport contracts and the actual local tool loop, not
real account entitlements. Live account verification is recorded separately.

## Independent clients and data directories

Biv Core and Biv are released together. The private HTTP protocol pairs a Biv
with the Biv Core of its own release and promises nothing across releases.
Biv reaches this runtime only through its socket and the `prepare` command; it
does not import Biv Core's code.

A client's own setup command (`biv setup`) pairs it with an instance by
adding a `setup` section to its `prepare --request-stdin` request
([client setup](core-contract.md#client-setup-through-prepare)). Run against an
empty data directory, that one call initializes the instance, starts the
engine, writes the client's owner-scope task and management capabilities to the
two private files it names (mode 0600) and registers its skill pack. Running it
again changes nothing until fewer than 7 days are left; then it issues a new
pair, and the old keys stay valid until they expire. After an upgrade it
replaces an engine started from another Biv Core executable, but only while no
run or process is active; otherwise it answers `waiting` with the count, and a
later call completes the switch. The capabilities never appear on stdout, in
`core.log` or in an error. `client register` keeps registering exact-folder
clients for other agents.

A folder's own `.agents/skills` loads only after the owner allows that folder.
Inspect and decide with `biv-core skills folders show|allow|decline PATH`;
see [folder skill consent](skills.md#folder-skill-consent).

Stored credentials are encrypted and bound to the absolute path of their vault
directory, so moving or renaming the data directory makes them unreadable. To
run another instance, name a different directory with `--data-dir`; Biv Core
never discovers or falls back to another profile.
Application-owned instructions may be supplied through the v1 `instructions`
field, or the diagnostic CLI's `--instructions` flag. The runtime enforces
permissions and execution limits regardless of application identity.
