# Explicit skill selection

Biv selects instructions from the Biv Core skill catalog. A selection is
always an exact `scope`, `id` and `sha256`. Skills do not grant file writes,
command execution, memory changes or access to another workspace.

## CLI

Pass a name or an exact reference to `run` or `plan`:

```sh
biv plan --provider openai --auth oauth --model MODEL \
  --skill doc-style --prompt 'Review the documentation'
biv run --provider openai --auth oauth --model MODEL \
  --skill workspace/go-review --skill user/doc-style \
  --prompt 'Review the changes'
```

`--skill workspace/go-review@<64-digit-sha256>` retains the existing exact
reference behavior. Names are case-sensitive and match either the catalog name
or the directory ID. Use `workspace/ID` or `user/ID` to disambiguate. Quote a
name containing spaces as one shell argument.

A name is resolved against one catalog snapshot, then its full document is
read and its hash checked against that snapshot. A changed, unavailable,
ambiguous or missing document stops submission. There is no first-match
precedence between workspace and user skills. Exact references are passed
through without a catalog read; Biv Core validates them at admission.

At most eight distinct skills can be selected. Repeated CLI selectors for
the same scope and ID are rejected. Prompt text is passed once, unchanged.

## On the screen

The 20 skills of the pack are built in, and your own skills in
`~/.agents/skills` join them; a folder's own skills are used only once that
folder is allowed ([below](#a-folders-own-skills)).
The terminal screen has no skill commands. Ask Biv what it can do and it
answers with a card of the pack's skills that are switched on. Skills are
otherwise chosen for each request as described under Automatic selection.

## Discovery and compatibility checks

`biv skills check` and ordinary `biv skills reload` read a fresh catalog
without changing its configuration. Use `--workspace PATH`, optional
`--scope all|workspace|user`, and repeat `--selected scope/id@sha256` to compare
selected revisions. Both commands print the native JSON report, including
unknown additive fields.

An observed hash is evidence, not a usability signal. A selection can be
`unavailable` while retaining an observed hash if another root in the same scope
cannot be read. Status distinguishes match, changed, missing and unavailable.
Rereading never replaces a selected hash.

The feature requires `runtime.skills-catalog.v1`. Unsupported cores are reported
explicitly. Checks never use management authority, inspect the client's disk,
probe executables, run a model, or install anything. Metadata diagnostics do not
certify complete YAML or another harness's compatibility.

## The skill pack

The 20 skills under `skills/` are built into `biv`. `biv setup` unpacks
them into a folder named by their content hash under `~/.biv/skills` and names
that folder as Biv Core's skill pack. Two pack roots with the same skill ID
make that skill unavailable, so setup removes an older root that holds only
the pack's own skills and says so. A new Biv build unpacks its own pack at
its first start and replaces the old root.

## A folder's own skills

A folder's own skills (`<folder>/.agents/skills`) load only after the folder
is allowed. Neither the
screen nor `biv run` and `biv plan` ask: an undecided folder loads none of its
own skills. `biv-core skills folders show|allow|decline DIR` shows and changes
the decision, and `biv doctor` shows it.

## Explicit additional roots

Root changes use separately configured management delivery. They replace the
complete set of additional roots for one exact workspace; the workspace and user
defaults remain. Paths must be canonical absolute directories on the core
machine. A workspace root must stay inside that workspace. An explicitly approved
user root can be external. Up to eight additional roots are supported.

First inspect the revision, then supply a stable request ID:

```sh
biv skills check --workspace /project
biv skills reload --workspace /project \
  --root user:/explicit/skills --expected-revision 0 --request-id roots_1
biv skills reload --workspace /project \
  --clear-roots --expected-revision 1 --request-id roots_2
```

These examples use management delivery from the existing runtime registration.
An explicit socket can instead use `--management-capability-file PATH`.
`--root` is repeatable; it cannot be combined with `--clear-roots` or read filters.
Revision/request-ID flags alone do not clear roots. A successful change prints
its receipt. Writes are not retried automatically.

An explicit revision conflict requires rereading before a new edit. Runtime
receipts make retained identical retries idempotent. Changes do not replace
running skill text. Relative reference reads are bound to the originally
projected source and refuse a source change, even when the new document has the
same hash.

## Automatic selection

Every screen request and every `biv run` and `biv plan` offers the model the
pack's skills, then the workspace's, in the catalog's order, without those
listed as switched off in `~/.biv/settings/skills.json` or
pinned for the run: at most 64 candidates, three selection attempts and 524288
raw bytes (`client.AutoSkills`). User skills are pinned only.

CLI `run` and `plan` also accept an explicit candidate allowlist, which
replaces that offer:

```sh
biv plan --provider openai --auth oauth --model MODEL \
  --auto-skill workspace/go-review --auto-skill user/doc-style \
  --auto-skill-calls 2 --auto-skill-bytes 131072 \
  --prompt 'Inspect the changes and use only relevant approved guides'
```

Each repeatable `--auto-skill` accepts the same name, scoped ID, or exact hash
reference as `--skill`. Names resolve to exact references before submission.
There are at most 64 candidates (an engine without `runtime.skills-pack.v1`
takes eight); they cannot overlap explicit selections.
Explicit and automatically selected documents together remain limited to eight.
An opt-in needs at least one free selection slot.

The default budget is two selection attempts and 131072 raw document bytes.
Limits are 1–8 attempts and 1–524288 raw bytes. Failed and malformed selection
attempts consume the attempt budget; later attempts are denied before reading
documents. Whole batches are checked before activation—no partial selection or
replacement with another candidate. Existing model-turn and context budgets
continue to apply.

The same run's model first sees bounded names and descriptions, not unselected
document bodies. Its native `skill_select` tool may select exact approved
scope/ID pairs and must give a reason. Only successfully selected bodies enter
the native conversation. Their hashes and originally resolved paths must still
match; references retain the same source binding as explicit selections.

An empty selection explicitly records that no candidate is relevant. A model
that never invokes selection produces `not-used`, without claiming irrelevance.
Unsupported descriptions, failures and exhausted budgets are recorded explicitly.
The core never substitutes an unrelated document. Plain Markdown or unsupported
description formats can still be read explicitly; automatic matching needs a
usable bounded description.

Native `skill_selection` records retain candidate provenance, selected documents,
reason, call/byte limits and consumed budget. Candidate approval does not grant
write, execution, memory, browser or installation permissions, switch provider,
model or authentication, or enable selection in descendant tasks. No separate
selector model is called. The feature requires `runtime.skill-selection.v1`;
older cores are refused instead of silently dropping the policy.
