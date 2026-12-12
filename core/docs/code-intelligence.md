# Language servers, selected edits and skills

Biv Core owns both services. Biv uses version-1 JSON over the existing
private Unix socket. Queries and selected skills do not grant file writes,
commands, credentials or dependency installation. Explicit edit application
uses the selected run's existing write grant and a separate exact action decision.
The OpenAI/Anthropic provider boundary is unchanged.

## Language servers

Start an installed, trusted executable explicitly:

```sh
biv-core lsp start --workspace /absolute/repository --language go -- gopls serve
biv-core lsp list
biv-core lsp status SERVER_ID
biv-core lsp stop SERVER_ID
```

There is no automatic discovery, download, restart or replay. The manager owns
the process group until stop/core shutdown. HTTP cancellation of an ordinary
query cancels that query, not the server. Initialization is bounded to 20 seconds.
The initial start request is idempotent: retry its exact `request_id`, workspace,
argv and language. A terminal attempt returns its existing record, never a
replacement process. Server records disappear on core restart; recorded edit
reviews and effect receipts remain in the owning run's journal.

An LSP client being read-only is **not an OS sandbox** for its executable.
The operator explicitly chooses that executable. The process inherits the core
environment except `OPENAI_API_KEY`, `ANTHROPIC_API_KEY` and
`ANTHROPIC_AUTH_TOKEN`. A server can read its dependency graph and perform its
own implementation-defined operations. Biv Core rejects unsolicited
`workspace/applyEdit` and server-requested commands. Explicit text-edit
responses remain proposals until selected and approved through the
[edit contract](lsp-edits.md).

| HTTP endpoint | Response |
| --- | --- |
| GET `/v1/lsp` | Array of complete server records |
| POST `/v1/lsp` | HTTP 202, server record with state/error |
| GET `/v1/lsp/{id}` | Server snapshot |
| DELETE `/v1/lsp/{id}` | Explicit stop, final server snapshot |
| POST `/v1/lsp/{id}/query` | `{result, error?}`; raw native evidence survives query failure |

Start fields: `request_id`, absolute clean `workspace`, nonempty `argv`,
`language_id`. Server fields: `id`, original `request`, `state`
(`starting`, `running`, `stopped`, `failed`), optional `pid`,
`position_encoding`, complete `capabilities`, optional `error`. HTTP acceptance
does not mean running; even failed starts retain their identity. A lost start
reply can be recovered from the list or identical retry.

Query fields: `method` (`definition`, `references`, `implementation`, `callers`,
`diagnostics`, `symbols`, `rename`, `code_action`, `formatting`, `completion`), workspace-relative
`path`, zero-based `line` and UTF-16 `character`, `include_declaration`.
`symbols` (`runtime.code-map-queries.v1`) sends `workspace/symbol` with `name`
(at most 256 bytes, no position); `path` then only picks the open document and,
for the code map, the language. This HTTP endpoint keeps the protocol's
zero-based positions. The model's `lsp_query` tool counts `line`, `character`,
`end_line` and `end_character` from 1, like `read_file`, search and the code
map's answers, for every method and server, and the engine subtracts one before
asking; 0 is refused, and an omitted position is the start of the file. A
server's own result, such as `implementation`, `callers` or an edit proposal,
still carries zero-based ranges, and the tool text says so.
`implementation` lists the types that implement the interface at the position;
`callers` lists the functions that call the function there, from the server's
call hierarchy (`runtime.lsp-impact.v1`). Both return the server's own answer.
Files must be regular UTF-8, at most 1 MiB, under a pinned workspace root.

Before each query the client tells the server what changed on disk since the
last one, as an editor does. An open document gets its new text, or is closed
when its file is gone; any other created, changed or deleted file, outside
hidden directories and `node_modules`, `__pycache__`, `target` and `venv`, is
sent in `workspace/didChangeWatchedFiles`. The baseline is taken when the
server starts. Past 20000 files only open documents are kept current.

### Code map

A run that sets `code_map` (`runtime.code-map.v1`) may call `lsp_query`
without `server_id` for any workspace file, and the engine answers from the
language server for the file's extension: `gopls` (Go),
`basedpyright-langserver` (Python), `typescript-language-server` (TypeScript
and JavaScript), `rust-analyzer` (Rust, build scripts and proc macros off),
`clangd` (C and C++) or `sourcekit-lsp` (Swift). The engine starts that server
on the language's first query in the workspace, runs at most two per workspace
(the least recently used one stops to make room), stops one five minutes after
its last query and, after an engine restart, starts it again on the next query.
It looks the executable up on `PATH`, then in `~/.local/bin`, `~/go/bin`,
`~/.cargo/bin`, `/opt/homebrew/bin` and `/usr/local/bin`; it downloads nothing,
and the model never names a program. A language whose server is missing answers
that it is not installed, and the run's instructions list each language with
`installed`. Starting a server runs a program, so a client needs the `exec`
grant to set `code_map`.

With `runtime.code-map-queries.v1` the code map answers `symbols`, `definition`,
`references` and `diagnostics` in short lines instead of the server's result:
`{"result":{"method","total","lines","files","loading","problems"},"error"}`.
Each line starts with `path:line:column`, 1-based as a compiler prints it and as
the tool's position arguments count. `symbols` adds the kind, name and container;
`definition` and `references` add the trimmed source line, read only for files
inside the workspace through the same root and limits as a queried document
(other locations are named, never opened); `references` are sorted by file and
position. `definition` with `name` and no position lists the workspace symbols
of exactly that name (a method also by its bare name). `references` with `name`
and no position asks for the references of each such declaration inside the
workspace, at most 8 (`[declarations truncated at 8 of N]`), at the name on its
line, and merges them once each; `include_declaration` still applies, a
declaration whose query fails is a `problems` line, and the call fails only
when all did. No such declaration is a `problems` line, not an error. `diagnostics` keeps
errors and warnings, waiting for the server's report on the file's current text
as any diagnostics query does (below); without `path` it covers every file the run's successful `write_file`
and `edit_file` calls named, at most 32 files of known languages within one
15-second query budget, and lists them in `files`. A file that fails is a
`problems` line, and the call fails only when every file did. An answer stops
at 100 lines or 32 KiB, a source line at 4 KiB (`[line truncated]`), and a cut
answer ends with `[METHOD truncated at SHOWN of TOTAL]`; `total` always counts
every item. A language with no installed server answers that it is not
installed. `implementation`, `callers` and the edit methods still return the
server's own result.

Such a server also gets each changed file of its languages opened and closed
once, so it reads the file before the query instead of whenever it acts on the
file event. Any query waits up to ten seconds while its server reports work
(`$/progress`, and rust-analyzer's `experimental/serverStatus`, whose first
report it awaits) and sets `loading=true` when that work still ran; once a wait
runs out, later queries report the same work without waiting again. A
`ContentModified` error is asked again once the server settles. `initialize`
names the workspace folder, without which pyright finds no files.

`biv-core lsp install LANGUAGE` installs the server version tested with the
code map into `DATA_DIR/language-servers`, through the language's own channel:
`go` runs `go install golang.org/x/tools/gopls@v0.24.0` with
`GOTOOLCHAIN=local`, so the person's own Go builds it or the install fails,
`python` runs Biv's own uv as `uv tool install --no-python-downloads --python
PYTHON basedpyright==1.40.2 --with nodejs-wheel-binaries==24.19.0` on Biv's own
Python (the server needs Python 3.10 or newer and brings its Node runtime as
that package), and `typescript` runs `npm install --ignore-scripts
typescript-language-server@5.3.0 typescript@6.0.3`. The code map looks in
`language-servers/bin` before `PATH`. `biv setup` asks `lsp install --json
--check LANGUAGE...` for the languages its working folder is a project of,
says a line before each download, and runs `lsp install --json` only for the
missing ones; `--check` installs and downloads nothing. Each version gets its own
directory and is linked only once its install finished; a partial one is
installed again, and one install runs at a time. Running servers keep their
binary, so a server started later uses the new one. rust-analyzer comes with
rustup, clangd and sourcekit-lsp with the Xcode command line tools. A run never
installs anything.

The read-only `route_map` tool (`runtime.route-map.v1`) needs no server. It
scans Go files under a workspace directory (not tests, vendor or hidden
directories; at most 4000 files) for routes registered with `Handle` or
`HandleFunc` and a literal pattern, and links each to the request paths the code
names. A path comes from a string literal or from a `+` chain that starts with
one, each joined value counting as one wildcard; a query string is ignored.
The link is `extracted` when the path is the route's, `inferred` when it has the
route's shape once wildcards and `%s`-style verbs read alike. The answer lists
`routes_total` and stops at 32 KiB, saying so; a narrower `prefix` shows the
rest. Run on a directory holding both a server and its client, it is their
contract map. A path assembled over several statements, such as a prefix kept in a
variable, is not followed, so a route with no caller may still be called. The
map points at code; it is not evidence that a request is made.
Positions inside surrogate pairs are rejected rather than moved.
Rename adds `new_name`; code actions support a paired range end and `only`;
formatting accepts `tab_size` and `insert_spaces`. Advanced queries can name
explicit extra `documents` before a multi-file proposal. They capture and
synchronize at most 64 files and 4 MiB of original text. Returned URIs are
never used to discover or read additional files.

Results include `server_id`, `method`, `path`, original `uri`,
`document_version`, `document_sha256`, `after_sha256`, `current`,
`position_encoding`, `source` (`response`, `pull`, `push`),
`version_status` (`matched`, `unversioned`, `stale`), full JSON-RPC `message`
and raw `payload`. Unknown/native fields and integers are never projected
through floating-point maps. External result URIs are preserved, not opened.
Advanced results also retain their exact `query`, captured `documents`, and
individually hashed `candidates` with bounded selected diffs.

`current=true` means the requested file's observed bytes/version match before
and after a successful query; advanced queries require every explicitly captured
document to match. It does not prove a workspace-wide snapshot,
complete dependency analysis, or that no edit-and-revert occurred between
observations. Pull diagnostics request a full report. Push diagnostics require
the exact URI and document version; omitted versions remain unversioned and
never current. Old versions do not finish the wait. Timeout may return stale
evidence with an error; no evidence is not an empty diagnostics array.

A query that produced document evidence returns HTTP 200 even on an operation
error so its original message can be retained: inspect the envelope's `error`.
Errors before a document result use the ordinary HTTP error response.
Limits: eight live servers, 64 synchronized files per server, 15 seconds per
query including its queue, 8 KiB headers, 4 MiB frames, 32 KiB stderr tail.
Stop has a three-second graceful budget followed by owned process-group cleanup.

## Skills

The catalog reads direct `SKILL.md` children under:

- `<workspace>/.agents/skills/<id>/SKILL.md` (`workspace` scope).
- `~/.agents/skills/<id>/SKILL.md` (`user` scope).

This is a document convention, not a dependency on another agent runtime.
Nothing in these directories is modified. Scopes remain distinct even when IDs
match. Root enumeration is capped at 256 entries per scope. Each document must
be a regular UTF-8 file no larger than 64 KiB; invalid entries are reported with
`available=false` and a `problem`, not silently truncated.

| HTTP endpoint | Response |
| --- | --- |
| GET `/v1/skills?workspace=...&scope=all` | Descriptors; scope may be user/workspace/all |
| GET `/v1/skills/{scope}/{id}?workspace=...` | Descriptor plus exact `content` |

Descriptors carry scope, ID, name, description, source path, SHA-256, byte size,
availability and problem. Simple frontmatter name/description fields are
display metadata only; this is not a full YAML interpreter. The entire original
document is the selected guidance, including unknown frontmatter.

## Connecting services to a run

Optional submission fields:

```json
{
  "skills": [
    {"scope": "workspace", "id": "example", "sha256": "64-hex-digit-inspected-hash"}
  ],
  "lsp_servers": ["EXPLICIT_SERVER_ID"]
}
```

Select at most eight unique skills and eight unique servers. The actual skill
hash must be inspected, not copied from this illustrative fragment. At run
preparation the core rereads selected skills and refuses changed content before
generation. Exact documents are journaled as `skills_projection`. Selected
servers must be running in the run's workspace; their descriptors are journaled
as `lsp_projection`. A missing server after restart is an error, not auto-start.

Only selected skills enable `skill_read`; it reads a bounded relative text
reference inside that skill and rechecks its selected main-document hash.
Symlink escapes and traversal are rejected. No skill can grant execution or
write permission through metadata or prose. Only selected servers enable
`lsp_query`; the model cannot start servers or query unconnected ones.
Advanced model queries return proposals only, including in Plan; they cannot
apply those proposals through this read tool.
Children inherit these exact references without widening parent grants.
These are run snapshots, not implicit persistent session preferences.

Biv supports `skills list|get`, repeated `run|plan --skill scope/id@sha256`,
`lsp list|status|query|review|decide`, and repeated `run|plan --lsp SERVER_ID`. Its client
preserves original replies and validates identity, hash and version claims.
