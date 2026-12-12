# Per-action decisions

`approval_policy: "ask"` adds a decision gate to already granted, model-requested
effects. Omitted policy or `"granted"` keeps the existing whole-run grant
behavior. `approval_policy: "guarded"` asks only for the calls the engine
classifies as dangerous; see [guarded actions](#guarded-actions). `allow_write`,
`allow_exec` and unmarked read-only Plan remain the upper
permission boundary: a decision cannot grant a forbidden operation.

With `runtime.investigation-commands.v1`, an ordinary Plan request can select
`investigation: true` and `allow_exec: true` together. This enables the existing
command executor and process tools without granting file-write or memory-write
tools. It does not turn arbitrary commands into read-only operations or provide
an OS sandbox. The client's exec authority, action policy and accident guard
still apply. Goal-owned and review-reference requests cannot select this path.
Delegated children must explicitly select both fields within the parent's
exec grant; omitted fields keep the existing read-only behavior.

`runtime.goal-memory-purpose.v1` keeps automatic reflection separate from an
ordinary memory-write grant. A goal's internal reflect/remember flow may use
`grants.memory_write` with its selected memory scope and frozen source checks.
Ordinary policy submissions and delegated children additionally require
`template.allow_memory_write`; the internal ceiling cannot enable their tools.
An empty memory scope still refuses the grant, and reflection runs themselves
remain read-only with no memory-write tool.

Gated tools are `write_file`, `edit_file`, `append_file`, `run_command`, `process_start`,
`process_input` and `process_cancel`. Read-only tools and process observation do
not ask. Delegated requests inherit the parent's policy. Explicit operator API
operations are already direct operator actions; this gate concerns model calls,
not editor keystrokes or the act of clicking a runtime cancellation control.

## Exact-action binding

Before executing an effect the core durably appends `approval_requested`:

- `approval.id`: a new action identity, not the model's tool-call ID.
- `approval.workspace`: the run's fixed workspace.
- `approval.tool_call`: the complete ID, name and original JSON arguments.
- `approval.sha256`: lowercase SHA-256 of compact JSON encoding
  `{"workspace":...,"tool_call":...}` in that key order.

The user reviews the actual tool arguments: file path/content or old/new text,
command argv, or process input/cancellation target. This is approval of that
exact request, not a frozen filesystem snapshot, a preview of every command
side effect, or proof that execution succeeded. An argument error from the
tool's validator stops the call before classification or approval; the executor
can still reject a validated call when it attempts the action.
If a tool has a handler for the run but was not offered on the turn that returned the call, the model receives a tool error without classification, approval, or execution.

The model/tool loop waits on journal changes and the run's deadline. Observer
disconnect does not decide, cancel or retry the effect. No model tool exists
that can issue a decision. The shared-workspace effect lock is acquired only
after approval; other run/child constraints are checked again then.

`approval_decided` contains `approval_decision` with:
`request_id`, `approval_id`, `requested_sequence`, `sha256`,
`decision` (`approve` or `deny`). All identity/digest fields must match the
requested action. An exact retry returns its original durable event, including
after the run ends. Reusing a decision ID with changed content or deciding an
already decided action under another ID conflicts.

Approve lets the existing executor attempt the call once; its real tool result
records success or failure. Deny executes nothing and delivers a permission
error to the model, which can continue within its remaining limits. Cancellation
or timeout expires an undecided action. Core restart marks unfinished runs
interrupted and never replays approvals or effects. Historical approved
decisions remain approvals, not execution receipts.

## HTTP and clients

| Endpoint | Meaning |
| --- | --- |
| GET `/v1/runs/{id}/approvals` | Undecided requests, `pending` or `expired`; at most one in a sequential run |
| POST `/v1/runs/{id}/approvals` | Explicit decision body; HTTP 201 with complete `approval_decided` event |

List entries contain `id`, `run_id`, `state`, and the complete original
`requested` event. Completed decisions are replayed through the ordinary run
event stream; list calls do not return an unbounded history. The internal view
can also represent `approved`/`denied` with its original `decided` event.

Limits: 128 requested actions per run, 4 MiB per hash-bound action, and the
existing 32 MiB run evidence budget. The core reserves room for the small
decision receipt before admitting a request. Reaching a bound fails the tool
request without starting its effect. Waiting consumes the run timeout, not a
command's not-yet-started execution timeout.

Biv exposes `PendingApprovals(ctx, runID)` and
`DecideApproval(ctx, runID, ApprovalDecision)`. Its typed boundary verifies the
original action digest and exact decision receipt while retaining all original
JSON, unknown fields and large numbers. Never discard or replace an uncertain
decision's request ID; retry the identical decision or find its event by replay.
Run replay must be contiguous from the requested cursor. A parent's report that
a child ended is not proof that the child's decision history has arrived:
Biv keeps that observer until its own replay completes and shows the
decision as unverified in the meantime. An unrelated digest or source sequence
cannot settle an uncertain decision, even when the approval ID matches.

```sh
biv run --provider openai --auth api-key --model MODEL \
  --prompt 'TASK' --allow-write --approval-policy ask
biv approvals list RUN
biv approvals decide --request-id DECISION_ID --approval APPROVAL_ID \
  --sequence REQUESTED_EVENT --sha256 INSPECTED_SHA256 --decision deny RUN
```

Runtime administration also accepts `biv-core run --approval-policy ask`.
These local API actions do not authenticate a human identity. Approval and
review/acceptance are separate records: approval precedes an attempted effect;
review and acceptance refer to already observed results.

## Accident guard

Before `run_command` or `process_start` (pipe or PTY) launches anything, the
core checks the command against a short blocked list. It also checks the text a
model sends with `process_input` to a shell that reads commands from its input
(`sh`, `bash`, `zsh`, `dash`, `ksh` or `fish` started without `-c` text or a
script file, or with `-s`) before sending it. Engine goal checks run through
`run_command`, so they are checked too. The guard applies whatever the
run's grants or `approval_policy`, and it refuses; it never asks. Under `ask`
the decision comes first, and an approved blocked command is still refused. A
refusal starts or sends nothing: the model gets the tool error
`blocked command: RULE. This needs the owner; do not try another way.`
(`tools.ErrBlocked`, neither an argument nor a permission error), the journal
records it as that call's error result, and the run continues.

- Recursive delete (`rm -r`, `-R`, `--recursive`, `find ... -delete`) of `/`,
  the home directory, a direct child of home or a top-level system directory
  (`/System`, `/Library`, `/Applications`, `/Users`, `/usr`, `/bin`, `/sbin`,
  `/etc`, `/var`, `/private`, `/opt`). A glob counts as every name it could
  match. Temp and workspace paths stay allowed.
- Disk erase or format: `diskutil` erase*, `partitionDisk`, `zeroDisk`,
  `secureErase`, `reformat`; `mkfs*`, `newfs*`; `dd` with `of=/dev/disk*` or
  `of=/dev/rdisk*`.
- Privilege change: `sudo`, `su`, `doas`.
- Engine credentials: any argument naming the data directory's `credentials`
  or `control` folder (the control folder keeps the key the operator token
  comes from), a token file `biv-core prepare` delivered, or `master.key`; `security delete-generic-password`,
  `delete-internet-password` and `delete-keychain`; `security find-*-password`
  with `-w` or `-g`.
- `git push` with `--force`, `-f`, `--force-with-lease` or a `+refspec`.
- `shutdown`, `reboot`, `halt` and `launchctl reboot`.

The guard reads argv and splits shell text on `;`, `&&`, `||`, `|`, `&`,
parentheses and newlines, respecting quotes. It looks inside `$(...)`,
backticks and `sh|bash|zsh -c`, skips `env`, `command`, `exec`, `nohup`,
`time`, `xargs`, `nice` and variable assignments, and expands `~` and `$HOME`.
It skips git's own options before the subcommand with their values (`-C`,
`-c`, `--git-dir`, `--work-tree`, `--namespace`, `--config-env`,
`--super-prefix`).
It guards against a model's mistake and is not a security boundary: a script
file, a variable, text piped into a shell or a command split across several
inputs gets past it. The owner's own
commands (`POST /v1/shell`, which Biv's `!` and `!!` use) and operator API
process and editor starts do not pass through it.

## Engine data

The file tools (`read_file`, `list_files`, `search`, `route_map`,
`write_file`, `edit_file` and `append_file`) never read or write the engine's
data folder or the token files `biv-core prepare` delivered, whatever the run's
grants or `approval_policy`. Setup records those files' paths, paths only, in
the data folder's `delivered-tokens.json`; a file delivered before setup kept
that record is covered once setup runs again. A path inside it,
also through a link the workspace holds, fails with the tool error
`protected path: PATH holds the engine's own data; file tools never read or
write it` (`tools.ErrProtected`), and `search` and `route_map` leave the folder
out. This matters only when the workspace contains them, as the home folder
does. A model run's workspace may not be `/`, also through a link: the
request fails with 409 `workspace_too_broad`.

## Classified actions

Before a model's tool call runs, the engine classifies what it can see the call
do: argv, shell text read as the guard reads it (plus pipes, redirections and
`cd`), text typed into a shell, and file tool paths. For deletes, pushes,
discards and rewrites it asks git a few local questions with a two-second
timeout; a question that fails counts as the dangerous answer. Each class it
finds is appended to the run's journal before the call runs, under every
`approval_policy`, as `action_classified`:

```json
{"kind":"action_classified","action":{"tool_call_id":"call-1","class":"git_push",
 "summary":"Push 3 commits from main to origin","targets":[{"kind":"remote","value":"origin"},
 {"kind":"branch","value":"main"},{"kind":"commits","value":"3","count":3}],"handling":"run"}}
```

`handling` is `run` when the call runs without asking, `ask` when the run's
policy holds it for a decision, and `refuse` when `guarded` refuses it in work no
one attends. A call the accident guard or the run's grants
refuse is not classified. `summary` is one plain English line of at most 120
characters. A target's `kind` is `path`, `remote`, `branch`, `tag`, `commits`,
`package` or `url`; a deploy also names its `project`, `app`, `environment`,
`namespace`, `context`, `stack` or `release`, and a scheduled job its `label`.
A path's `count` stops at 10,000, which means 10,000 or more. `sends` is true
on `credential_access` when the same call also uses the network.

These classes are the dangerous ones; under `guarded` they ask first:

| class | what |
| --- | --- |
| `delete_recursive` | `rm -r`, `find -delete` or `git clean -d`: outside the workspace always, the temporary folders excepted; in a git repository only what git cannot bring back (untracked files that are not ignored, changes not in the index); in a workspace that is not a git repository everything but `node_modules`, `dist`, `build`, `target`, `.venv`, `__pycache__`, `.next`, `.cache` and `coverage` |
| `delete_outside` | `rm`, `unlink`, `rmdir` or `mv` of an existing path outside the workspace and the temporary folders |
| `overwrite_outside` | `cp`, `mv`, `install`, `ln -f`, `dd of=`, `>`, `>>` or `tee` onto an existing file there |
| `git_push` | `git push`, not `--dry-run` |
| `publish` | npm, pnpm or yarn publish; cargo publish; twine upload; poetry, flit or hatch publish; gem push; gh release create, upload or edit; docker or podman push |
| `deploy` | vercel, netlify, fly, firebase, wrangler, gcloud, kubectl, helm, terraform, pulumi, aws, cdk and serverless deploys, and `gh workflow run`; never `--dry-run`, `terraform plan`, `kubectl diff` or `helm template` |
| `permissions_outside` | `chmod`, `chown` or `chgrp -R` outside the workspace and the temporary folders |
| `download_to_shell` | a download piped or substituted into a shell or interpreter: `curl \| sh`, `bash <(curl ...)`, `sh -c "$(curl ...)"` |
| `shell_startup` | writing `~/.zshrc`, `.zprofile`, `.zshenv`, `.bashrc`, `.bash_profile`, `.profile` or `~/.config/fish/config.fish` |
| `scheduled_job` | a crontab change; `launchctl load`, `bootstrap`, `enable` or `submit`; writing a LaunchAgents or LaunchDaemons folder |
| `credential_access` | a command or file tool naming `~/.ssh`, `~/.gnupg`, `~/.netrc`, `~/.aws/credentials`, `~/.config/gh/hosts.yml`, `~/.docker/config.json`, `~/.git-credentials`, `~/.pypirc`, `~/.npmrc` or `~/Library/Keychains`, a search over them, or `security export` or `dump-keychain` |
| `discard_changes` | git commands that can lose work: `git reset --hard`, a checkout or restore of changed files, `git clean -f` (counting ignored files with `-x` or `-X`), `git stash drop` or `clear`, when they would lose changes; always deleting, renaming or overwriting a branch or a tag (`branch -d`, `-D`, `-m`, `-M`, `-C`, `-f`; `tag -d`, `-f`), `commit --amend`, `rebase`, `reset` to another commit, `filter-branch`, `filter-repo`, `update-ref`, `reflog expire` or `delete`, `gc --prune`, `prune`, `worktree remove --force` and `rm -f` without `--cached` or `--dry-run`; `checkout -B` or `switch -C` onto a branch that exists. Options count in short clusters and as unique abbreviations, after git's own options and through aliases up to four deep; an alias that cannot be read asks |
| `remote_write` | a curl or wget request with a body or a method other than GET or HEAD to another host; gh pr and issue changes; `gh api` with a method; git send-email; mail |

These classes are only recorded: `network` (hosts, when visible),
`install_local`, `install_machine`, `write_outside` (a new file outside the
workspace and the temporary folders), `git_local` (commit, merge, listing,
creating or copying a branch, listing or creating a tag, and revert on loop
runs), `keep_process` (`process_start` with `keep`) and `opaque`
(a script, a make or npm run target, or an inline program whose effects the
engine cannot see). Like the guard, classification sees only a call's shape
and is not a security boundary. Older journals also record history rewrites
as `git_local` or `git_rewrite`; they now ask as `discard_changes`.

## Guarded actions

With `runtime.guarded-actions.v1`, `approval_policy: "guarded"` lets granted
calls run without asking, except the ones the engine classifies as dangerous
([classified actions](#classified-actions)). Such a call waits once through the
same bound decision as `ask`. `approval_requested` also carries
`approval.danger`: the call's first dangerous action `{class, summary, targets,
sends?}` and `more`, how many further dangerous actions the same call has
(omitted when none). The digest still covers only the workspace and the tool
call. An approval covers that one call; the same command again asks again. Deny
gives the model the permission error, as under `ask`, and the accident guard
still refuses its list first.

After approve, before the effect lock, the engine classifies the call again. It
runs only if the dangerous actions name the same targets (file and commit counts
aside) and those are still the same: the same files (device, inode and type,
globs expanded again), the same commits and remote URL to push, the same
uncommitted state, the same executables and the same workspace. Otherwise
nothing runs and the model gets

```json
{"refused":"approval_target_changed","class":"git_push","targets":[...],"tool_error":"..."}
```

with the targets as they are now; making the call again asks again. A swap
between that check and the effect itself is not caught.

Work no one attends never waits. A request may say `unattended: true`, and the
work of an agent client is unattended whatever it says. Under `guarded` its
dangerous call is refused before anything starts with
`{"refused":"needs_owner","class":...,"summary":...,"targets":[...],"tool_error":...}`,
journaled with `handling: "refuse"`, and the run goes on. Unattended removes only
the waiting: `ask_user` is still offered and its question waits for the caller.
`approval_policy: "ask"` with `unattended: true` fails with 400, since every gated
call would wait until the deadline. Children copy the request, so they inherit
`guarded` and `unattended`. A goal's run holds for a decision as under `ask`,
within the goal's deadline, unless it is unattended. Image generation stays
offered under `guarded`. The model's instructions say that a dangerous call
waits or comes back refused, and not to try another way.
