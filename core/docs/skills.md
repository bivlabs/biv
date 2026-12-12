# Skill catalog and compatibility diagnostics

Biv Core reads skill instructions as data. Selection remains explicit and pins
up to eight scope/ID/SHA-256 references. Discovery, inspection, and rereading do
not run scripts, import modules, preprocess shell commands, install packages,
probe PATH, inspect credentials, or grant tools. Optional bounded automatic
selection uses only a caller-approved candidate list; it is disabled by default.
There is no background watcher or cached skill body.

The default roots are the exact workspace's `.agents/skills` and the runtime
user's `~/.agents/skills`. The workspace's own root enters the catalog only
after its folder is allowed (see [Folder skill consent](#folder-skill-consent)).
Operator-registered pack roots add scope `pack` to
every workspace (see [Pack roots](#pack-roots)). Discovery considers immediate child directories with
`SKILL.md`, including confined symlinks. It does not search ancestors, recurse
through grouping folders, discover root Markdown files, or interpret ignore files,
package manifests, other harness settings, or sidecar MCP configuration.

Each root permits at most 256 directory entries. An overflowing root is reported
as inaccessible rather than partially selected. IDs use 1-80 ASCII letters,
digits, dots, underscores, and hyphens, beginning with an alphanumeric character.
Every document/reference must be a regular UTF-8 file of at most 64 KiB. Reads
use `os.Root` confinement and same-file checks. Hashes cover the exact original
bytes; content, line endings, and old Markdown are preserved.

The runtime may approve eight additional roots per exact workspace. Each root
has scope `workspace` or `user` and a canonical absolute directory path.
Workspace roots must remain inside that workspace, including after symlink
resolution. An operator may approve an external user root explicitly. A root
must exist when approved; subsequent inaccessibility is diagnostic evidence.
Defaults remain and duplicate root registrations are rejected. Multiple roots
with the same scope/ID produce one unavailable descriptor with all source
locations. Get, selection resolution, and reference reads refuse that ambiguity.

## Pack roots

Capability: `runtime.skills-pack.v1`. The operator registers up to four
runtime-wide pack roots once:

```
biv-core skills packs add /absolute/pack
biv-core skills packs remove /absolute/pack
biv-core skills packs list
```

The CLI makes a relative argument absolute; the root must already be an
existing canonical directory (no symlink in its path). The registration is the
approval for that external directory. Adding a registered root again changes
nothing; a fifth root is refused. A pack root's immediate child folders are
skills with the same discovery, 256-entry limit, `os.Root` confinement,
same-file checks and hashing as the other roots. They list with scope `pack`
in every workspace, after workspace and user entries. An unreadable or
overflowing pack root is a root problem like any other, and two pack roots with
the same ID produce the one unavailable descriptor described above.

`GET /v1/skills/packs` and `POST /v1/skills/packs` require the operator or an
owner-scope management capability (grant `manage`). The
post body is `{"action":"add"|"remove","path":"/absolute/pack"}`; both
return `{"packs":[...]}` in registration order. A non-canonical path or unknown
action returns 400, a fifth root 409, and removing an unregistered root 404.
The list is kept in `skills-catalog/state.json` as the optional `packs` array,
under the same lock, bounds and fail-closed reading as workspace roots.

## Folder skill consent

Capability: `runtime.folder-skill-consent.v1`. A folder's own skills, the
children of `<folder>/.agents/skills` (scope `workspace`), load only after the
owner allowed that folder. The engine keeps one decision per folder: `allowed`,
`declined`, or `undecided` when none is recorded. Declined and undecided
folders contribute no workspace-scope skill to `GET /v1/skills`, skill
resolution, automatic selection or reference reads; user-scope skills, pack
roots and roots an operator approved for the workspace with `skills reload` are
unaffected. The rule is the same for headless runs and every client, and the
engine never prompts: a client asks the owner and records the answer.

The key is the folder's absolute path with symlinks resolved, so every alias of
a folder shares its decision. A folder whose `.agents/skills` is the user root
(the home directory) is not a folder-skills case: its decision reads
`user_root`, its skills load as user skills, and recording a decision for it is
refused. A changed decision applies from the next run; the engine never needs a
restart. Documents already pinned in a running run's context stay there; that
run's later skill reads and automatic selections follow the new decision.

```
biv-core skills folders show /absolute/folder
biv-core skills folders allow /absolute/folder
biv-core skills folders decline /absolute/folder
```

`GET /v1/skills/folders?workspace=/absolute/folder` requires workspace-scoped
`read`, so a client limited to exact folders reads the status of its own
folders. It reports the folder's own skills whatever the decision:

```json
{"workspace":"/absolute/folder","folder":"/resolved/folder","decision":"undecided",
 "count":2,"skills":[{"id":"review","name":"review"},{"id":"deploy","name":"Deploy"}]}
```

Before a run in a folder with `count` above zero and `decision` `undecided`, a
client can ask the owner once. `POST /v1/skills/folders` with
`{"workspace":"/absolute/folder","decision":"allowed"|"declined"}` records the
answer and returns the same status. It requires the operator or an owner-scope
management capability (grant `manage`); a client limited to exact folders
cannot set it. A folder that does not exist or is not a directory returns 400.

Decisions are stored in `skills-catalog/folders.json` in the data directory,
mode 0600, written under the catalog lock with the same atomic replacement and
fail-closed reading as `state.json`; at most 4096 folders are kept. A data
directory without the file, including every one made before this feature, has
no decisions. Builds before this feature ignore the file and load every
folder's skills.

## Supported metadata

The Agent Skills specification defines `name` and `description`, with optional
`license`, `compatibility`, `metadata`, and experimental `allowed-tools`.
Biv Core implements bounded advisory inspection, not a full YAML parser or
another harness's execution model.

Display extraction preserves the existing simple name/description behavior.
Diagnostics recognize top-level plain scalar strings or simple matching quotes
without escape processing. Description and compatibility accept `>`, `|-`, `|`,
and `>-` indented blocks, joined for display. Frontmatter inspection is limited
to 256 lines and 64 findings. Nested YAML, arbitrary metadata mappings, tags,
anchors, aliases, duplicate fields, unsupported block forms, and invalid fields
are reported. Raw text remains available despite advisory findings. A legacy
document without frontmatter remains selectable.

Diagnostics check simple names, required descriptions, and the 64/1024/500
name/description/compatibility limits. Directory/name mismatch is advisory.
Tool declarations use whitespace-separated tokens, including tokens such as
`Bash(git:*)`. They do not expand grants. Compatibility text remains an unverified
declaration; the runtime never guesses whether executables, accounts, network
access, or packages are available. Harness fields such as `mcp`, `hooks`,
`context`, `agent`, `model`, and `disable-model-invocation` have no runtime effect.
This is not a certification of full Agent Skills or harness compatibility.

## Wire contract

Capability: `runtime.skills-catalog.v1`.

Existing `GET /v1/skills` and `GET /v1/skills/{scope}/{id}` retain their descriptor
and exact-document shapes. All reads re-read current disk content.

`GET /v1/skills/check?workspace=<exact absolute workspace>&scope=all` requires
workspace-scoped `read`. Scope accepts omitted, `all`, `workspace`, `user` or
`pack`, as does the scope of `GET /v1/skills` and `GET /v1/skills/{scope}/{id}`.
Optional `selected` is a URL-encoded JSON array of at most eight existing
`{scope,id,sha256}` references, at most 4096 decoded bytes. Selected entries are
checked even when absent or outside the scope filter. Ordinary client
`skills reload` performs this read-only GET.

The check response is:

```json
{
  "observed_at": "2026-11-10T00:00:00Z",
  "workspace": "/project",
  "revision": 0,
  "roots": [
    {
      "scope": "workspace",
      "path": "/project/.agents/skills",
      "default": true,
      "accessible": true
    }
  ],
  "entries": [
    {
      "descriptor": {
        "scope": "workspace",
        "id": "example",
        "name": "example",
        "description": "Example guidance",
        "path": "/project/.agents/skills/example/SKILL.md",
        "sha256": "64 lowercase hexadecimal characters",
        "bytes": 120,
        "available": true
      },
      "sources": ["/project/.agents/skills/example/SKILL.md"],
      "findings": [],
      "declared_tools": [],
      "compatibility": ""
    }
  ],
  "excluded": [],
  "excluded_truncated": false,
  "selection_checks": []
}
```

All arrays are present, including when empty. Root and descriptor `problem` are
optional strings; unavailable descriptors omit `sha256`. A source lists the
registered location, while descriptor paths identify the resolved source
directory containing `SKILL.md`. Findings are
`{code,field,message}`, where an empty field denotes a document-wide finding.
Codes are `missing_frontmatter`, `missing_field`, `invalid_field`,
`unsupported_format`, `unsupported_field`, `harness_field`, `advisory_tools`,
`advisory_compatibility`, `ambiguous_id`, and `unavailable`.

Excluded entries are `{scope,path,reason}`, bounded to 256 per report;
`excluded_truncated` signals omitted diagnostics. Root overflow produces a
root-level problem and exclusion, without partial discovery.
Selection checks contain `{scope,id,expected_sha256,status}` and optional
`observed_sha256` and `problem`. Status is `match`, `changed`, `missing`, or
`unavailable`. A read failure or ambiguous ID is unavailable; a missing entry
retains the expected hash and has no observed hash. Unavailable selections include
the reason in `problem`. An unavailable selection may
still carry `observed_sha256`: one readable source can supply its current hash,
while an unreadable competing root in the same scope prevents ruling out another
source with that ID. Both expected and observed hashes remain useful evidence,
but the `unavailable` status means the selection is not usable, even if they match.
Clients must use status for usability rather than the presence or equality of
hashes. The observation time is
the start of a fresh scan, not a transaction across independently changing files.

`POST /v1/skills/reload` requires the operator or an owner-scope management
capability (grant `manage`). Neither a caller name nor any body field can supply
this authority. The body replaces the complete additional root
set for exactly one workspace:

```json
{
  "workspace": "/project",
  "request_id": "stable-caller-id",
  "expected_revision": 0,
  "approved_roots": [
    {"scope": "user", "path": "/explicit/external/skills"}
  ]
}
```

The array is required; `[]` clears approvals. Request IDs follow the ID character
rules above. The strict JSON body is limited to 64 KiB. Success returns HTTP 200:

```json
{
  "workspace": "/project",
  "request_id": "stable-caller-id",
  "revision": 1,
  "updated_at": "2026-11-10T00:00:00Z"
}
```

Identical retained retries return their original receipt without restoring old
roots. Changed reuse of an ID or stale revision returns HTTP 409. Invalid paths,
scope, IDs, JSON, missing arrays, and bounds return 400. Authentication and
capability errors retain existing 401/403 semantics. Missing documents return
404; same-scope ambiguity returns 409. Missing or invalid initialized catalog
configuration returns 503 for all catalog endpoints.

Configuration lives under the runtime's explicitly configured data directory at
`skills-catalog/state.json`. A new directory initializes once; an existing
directory with missing, corrupt, oversized, or symlinked state fails closed and
preserves its bytes. A separate `skills-catalog.initialized` marker under the
data directory prevents loss of the entire catalog directory from being treated
as first setup; loss or corruption of the marker also fails closed. First setup
requires both the marker and catalog directory to be absent. Reads never
initialize or repair storage. Configuration is
bounded to 1 MiB and 128 workspaces, with the latest 32 request receipts per
workspace. Mutations lock the stable directory, write and sync a private temporary
file, atomically rename it, and sync the directory. There is no migration or
inference of paths from other products.

Each run records exact selected documents in `skills_projection`. `skill_read`
uses that durable projection's original source path and refuses a different
current source even if the new source has identical `SKILL.md` bytes. Reference
reads remain confined to the selected skill directory and confer no write or
execution permission.

## Bounded automatic selection

Capability: `runtime.skill-selection.v1`. A run may opt in with:

```json
{
  "auto_skills": {
    "candidates": [
      {"scope": "workspace", "id": "example", "sha256": "<exact document hash>"}
    ],
    "max_calls": 2,
    "max_bytes": 131072
  }
}
```

The policy is optional; omitted or null means disabled. `candidates` contains
1..64 distinct valid scope/ID/SHA-256 refs, in scope `workspace`, `user` or
`pack`. `max_calls` is an integer in 1..8;
`max_bytes` is an integer in 1..524288. These limits have no implicit defaults.
Optional `tasks` (default false) hands the policy to descendant tasks, below.
Candidates cannot overlap explicit `skills`, and eight explicit skills leave
no automatic slot. Explicit plus automatically activated documents never exceed
eight. Request parsing and run admission copy the policy and candidate slice;
public snapshots cannot mutate the admitted policy.

Preparation resolves exact caller hashes and persists a metadata-only
`skill_selection` event with outcome `prepared`. The model sees scope/ID, name,
and description only, without candidate bodies, hashes, or source paths.

Preparation runs in every run, including a later goal step. A candidate that is
missing, whose current hash differs, or whose description is unsupported (see
below) is dropped from that run and recorded in the prepared receipt's
`dropped` array as `{scope,id,sha256,status}` with status `missing`, `changed`
or `unsupported`, plus `observed_sha256` for a changed one and a short `reason`
for an unsupported one; the run goes on with the other candidates. Explicit
`skills` pins still fail the run when stale.

The candidate metadata the model sees, as a JSON array, is bounded to 8,000
bytes. When it is larger, every description longer than a common byte limit is
cut at the last word boundary with an ellipsis (`…`), using the largest limit
that fits but never below 64 bytes. If the metadata still does not fit at 64
bytes, candidates are left out from the end of the given order until it does,
and the prepared receipt lists them in `omitted` as `{scope,id,sha256}`.
Receipt `candidates` keep the full descriptions of the offered candidates
only; dropped and omitted candidates cannot be selected in that run.
Descriptions must be nonempty plain scalars, simple matching quoted strings
without escapes, or `>`, `>-`, `|`, `|-` indented blocks. Frontmatter must close
within 256 lines. Names are bounded to 256 bytes and descriptions to 4096 bytes,
without NUL. A candidate whose description is missing, duplicated, complex,
multiline without a block marker or otherwise unsupported is dropped with status
`unsupported`; earlier versions failed preparation with an `unsupported`
receipt, which their journals keep. Legacy Markdown remains available for
explicit selection. Advisory metadata and vendor fields neither confer
authority nor disqualify a usable description.

The native read-only tool `skill_select` uses this strict argument schema:

```json
{
  "type": "object",
  "properties": {
    "skills": {
      "type": "array",
      "maxItems": 8,
      "items": {
        "type": "object",
        "properties": {
          "scope": {"type": "string", "enum": ["user", "workspace", "pack"]},
          "id": {"type": "string"}
        },
        "required": ["scope", "id"],
        "additionalProperties": false
      }
    },
    "reason": {"type": "string", "minLength": 1, "maxLength": 2048}
  },
  "required": ["skills", "reason"],
  "additionalProperties": false
}
```

`skills` must be a non-null array. `[]` explicitly records that no candidate
is relevant. `reason` must be nonblank and at most 2048 UTF-8 bytes. Scope/ID
must come from the admitted candidates; model-provided hashes or paths are
invalid. Every committed `tool_started` attempt consumes a call, including
malformed and failed attempts. Static tool definitions remain advertised after
exhaustion; further calls receive an explicit budget denial without document
reads. Duplicate, already selected, unauthorized, oversize, and over-slot batches
are rejected before document loading. Valid batches activate atomically.

Each activation rechecks the prepared hash and original resolved source,
including current root configuration, confinement, and ambiguity. Root changes
cannot redirect a prepared candidate even if the replacement has identical
bytes. The byte budget counts cumulative successfully selected raw document
bytes, excluding explicit skills, metadata, JSON overhead, and `skill_read`
references. Hash/source failures activate nothing. Existing per-document and
reference limits remain 64 KiB.

`Event.Kind` is `skill_selection`; `Event.SkillSelection` has JSON key
`skill_selection` and the following fields:

| Field | Meaning |
| --- | --- |
| `outcome` | `prepared`, `selected`, `none`, `failed`, `budget-exhausted`, or `not-used`; `unsupported` only in journals of earlier versions |
| `candidates` | Optional metadata descriptors with scoped identity, exact hash, resolved source path and byte count; never bodies |
| `requested` | Optional model-requested scope/ID choices |
| `selected` | Optional exact newly selected `skills.Document` bodies and source descriptors |
| `reason`, `tool_call_id` | Optional model reason and native call identity |
| `calls`, `max_calls` | Committed attempts including the current attempt, and admitted limit |
| `bytes`, `max_bytes` | Cumulative selected raw bytes, and admitted limit |
| `error` | Optional explicit failure diagnostic, or the unsupported-format one of an earlier version |

A successful tool result uses the same receipt shape. Its selected documents
enter the conversation once through the ordinary native tool result; the
durable selected receipt is the automatic skill projection. `skill_read`
accepts explicit or successfully selected documents only and uses their first
durable source binding. An unselected candidate cannot be read through
`skill_read`. Existing workspace read grants remain unchanged.

`none` is an explicit model decision. `not-used` records that a prepared run
ended without invoking selection, even if its model request failed or was
cancelled. Silence never establishes relevance. Selection receipts do not
assert task success; the native terminal run state is authoritative. The
`not-used` receipt is committed before the terminal state, and before the
completion audit on success. Successful settlement holds the same lock as
instruction admission, so accepted input is handled before this final receipt.
Post-loop finalization cannot append selection records to a terminal run.
After a crash, original prepared/attempt/selected receipts survive and the native run
becomes interrupted. Recovery does not replay selection or fabricate a missing
tool result.

Selection uses the existing provider run, native messages, executor and
ordinary model-turn/context limits. It makes no extra selector request, changes
no account/provider, and adds no grant. Tool definitions and system/cache hashes
stay static within the run. By default descendant tasks clear `auto_skills`;
candidates, automatic selections and their budgets do not implicitly transfer.
With `"tasks": true` every descendant task of that run (and of its descendants)
receives the same candidates and limits and prepares them again in its own run,
with its own call and byte budget; nothing the parent selected carries over.
The opt-in is explicit because the client that approved the candidates decides
whether its delegated work may load them, rather than the engine transferring
that approval on its own.

A goal template's `auto_skills` is admitted with the goal and copied into every
step its policy submits; a policy may omit it or restate it unchanged, and any
other value is refused as a template change. The goal's memory reflection run
carries no skills. A later session continuation retains native conversation
history but needs its own explicit skill or automatic policy for new skill tools.
