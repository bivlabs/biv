# Biv Core

Biv Core is an independent Go execution runtime for agent applications. This
repository owns the core, providers, authentication, credential persistence,
workspace tools and the run lifecycle. Biv is a separate client product; do
not develop its UI or duplicate its application workflow here.

## Ownership

- `cmd/biv-core`, `internal/cli`: runtime administration and diagnostic CLI.
- `internal/loginstart`: the single per-user login item behind
  `biv-core login-start` (a launch agent on macOS; other systems have none yet).
- `internal/core`: model/tool execution, context, runs and durable journals.
- `internal/provider`: direct OpenAI API-key/OAuth and Anthropic API-key
  transports. The Claude subscription has no direct transport (Anthropic's
  terms); it runs only through `claudecode`.
- `internal/provider/claudecode`: the Claude subscription through the unmodified
  Claude Code executable, which keeps that login; off until the instance's owner
  turns it on.
- `internal/quota`: latest plan-limit status each subscription route reported.
- `internal/access`, `internal/credentials`: credential and refresh ownership.
- `internal/tools`: explicitly granted workspace actions.
- `internal/videolook`: starts `biv-video` from the engine's own folder for
  `look_at_video`, hands it the opened file as descriptor 3 and checks its reply.
- `internal/desktop`: the engine end of the computer program's socket under
  `<data>/helper/`. It starts nothing; it waits for the `biv-computer` a screen
  starts.
- `internal/service`: transport-independent thread, turn, decision and history
  operations, and access checks shared by the two transports.
- `internal/server/rpc`: the connection listener, method dispatch, ordered
  view, snapshots, replay, per-screen queues and content references.
- `internal/server`, `internal/client`: private Unix-socket HTTP/JSON protocol,
  frozen while the connection protocol replaces it: fixes only, no new routes.
- `protocol/`: the connection protocol's types (JSON-RPC 2.0, one message per
  line), its own module that never pulls in the engine or its heavy
  dependencies, so screens can import it; a module it needs is approved and
  pinned in `protocol/deps_test.go`. Check it from `core/protocol` with the
  same commands, without the build.
  Regenerate its schema from `core/` with
  `BIV_PROTOCOL_SCHEMA_UPDATE=1 GOWORK=off go test -count=1 -run '^TestSchema$' ./internal/protocolschema/`.
- `internal/repocheck`, absent from public snapshots because it names what it
  bans: a test that keeps private paths, names and identifiers out of the
  tree. Where it is present, it runs with the rest of `go test ./...`.
- `docs/core-contract.md`: authoritative client protocol and ownership,
  including the owner and operator roles.

Clients such as Biv communicate through this protocol. They do not import
these internal packages, own credentials, start an embedded engine, or require
a shared build. Both repositories build independently with `GOWORK=off`.

## Dependencies

macOS first. Use the standard library where it serves. Where a verified,
permissively licensed module serves a feature's quality or upkeep better, use
it at a pinned version, and list it here and in `THIRD_PARTY_NOTICES.md`.

- Document readers: `github.com/klippa-app/go-pdfium` (PDFium in WebAssembly on
  `github.com/tetratelabs/wazero`, no cgo) for PDFs, `github.com/gen2brain/h265`
  for HEIC, `golang.org/x/image` for WebP, TIFF, BMP and scaling,
  `golang.org/x/text` for CP949. PDFium runs on wazero's interpreter, because a
  release signed with the hardened runtime may not run code made at run time;
  `helper/macos/release.sh` runs this package's tests in a binary signed as the
  programs are. The document readers and their tests run no outside program.
- Web sources: `github.com/JohannesKaufmann/html-to-markdown/v2` on
  `golang.org/x/net/html` turns HTML into Markdown, and `golang.org/x/text`
  decodes legacy charsets.
- `golang.org/x/sys` places the vault key file with an exclusive rename and sets
  its Time Machine exclusion on darwin.
- Local stores: `modernc.org/sqlite` bundles SQLite (public domain) for
  `internal/store/sqlite`, without cgo. The standalone `protocol` module does
  not depend on it.
- `github.com/sqlc-dev/sqlc` is pinned in `tools/sqlc` for generation only.
  From `core/` run `go tool -modfile=tools/sqlc/go.mod sqlc generate -f <package>/sqlc.yaml`
  for each package under `internal` that has one; CI regenerates them all.
  The generator does not ship and needs no runtime notice.
- MCP guest: `internal/ext/mcpclient` uses `github.com/modelcontextprotocol/go-sdk`
  v1.8.0. `github.com/google/jsonschema-go` is a runtime dependency through the
  SDK and also generates and validates fixtures in `internal/protocolschema`.
  The SDK brings `github.com/segmentio/asm`, `github.com/segmentio/encoding`,
  `github.com/yosida95/uritemplate/v3`, `golang.org/x/oauth2`, `golang.org/x/sync`
  and `golang.org/x/time`. Neither the builder nor `protocol` imports the SDK.
- Pinned downloads: `internal/ext/runtimes` downloads bun 1.3.10 and uv 0.10.4
  for extension runners and CPython 3.13.18 from python-build-standalone
  (release 20261201): for calculations only when this computer has no Python
  of its own, and for the Python code checker `lsp install python` builds,
  which needs a Python newer than the one Apple ships. Each is a release
  archive pinned by its SHA-256 and unpacked into the data directory; none is
  linked or shipped, and `THIRD_PARTY_NOTICES.md` names them with their licenses.

## Constraints

- No external agent harness except Claude Code for the Claude subscription
  route; no reference-project dependency, account or billing fallback, or
  automatic OS login startup, except the single per-user login item that
  `biv setup` registers for the default data directory: it starts the engine
  once at login, never supervises it, and the person turns it off with
  `biv setup --login-start off`. A named model slot may move to another provider's
  subscription model at its plan-limit lines; never to another account or an
  API key.
- The version-1 encrypted-record identifier (`BIV\x00\x01`), the Keychain
  service and the vault directory binding are storage protocol constants.
  They took the Biv names once, at the rebrand, when data written under the
  old names was backed up and left behind; do not change them again. Never
  move, rekey or delete user credentials implicitly. The one exception: each
  vault's key moves once from its legacy Keychain item into the vault's
  `master.key` file (docs/operations.md, Vault key file).
- Default runtime data belongs to Biv Core's own data directory. Another
  directory is used only when named with `--data-dir`; never discover or fall
  back to another profile.
- `internal/tools/guard.go` refuses a short list of catastrophic model commands
  (docs/action-approvals.md, Accident guard). It refuses and never asks, it is
  not a security boundary, and the owner's `/v1/shell` commands do not pass
  through it. Keep the list short.
- Every form a version-1 build writes keeps parsing for good: journals,
  stored records and files. The version-1 record bundle in
  `internal/testdata/v1records` proves it, reread by the `TestV1Records*`
  tests (`TestV1RecordsProfileRereads`, `TestV1RecordsRunJournalsReread`,
  `TestV1RecordsStoresReread`, `TestV1RecordsProcessJournalRereads`,
  `TestV1RecordsBackupRereads`). Each of those tests lives in a package that
  `go test ./...` runs: a test under a `testdata` directory is skipped by
  `./...` and proves nothing. `BIV_V1_RECORDS_UPDATE=records` writes the
  bundle again through the current engine and then its goldens, and
  `BIV_V1_RECORDS_UPDATE=1` rewrites only the goldens; neither is run to make
  a failing reread pass. When a string the engine reads back changes,
  keep accepting the version-1 form. Forms only pre-release builds wrote are
  not read, except two kept for one release: the vault key's move out of the
  login Keychain and the JSON-store import (`storage migrate` with its startup
  refusal). The rebrand exception stays: data written under the old product
  names is backed up, not read.

## Checks

Run from the repository root; all must pass. The tests run as three commands,
so that no test binary nears the 20-minute limit: `internal/core` runs in two
halves whose name patterns together cover every test.

- `GOWORK=off go test -race -shuffle=on -count=1 -timeout 20m $(go list ./... | grep -v '/internal/core$')`
- `GOWORK=off go test -race -shuffle=on -count=1 -timeout 20m -run '^Test[A-G]' ./internal/core/`
- `GOWORK=off go test -race -shuffle=on -count=1 -timeout 20m -run '^(Test[^A-G]|Example|Fuzz)' ./internal/core/`
- `GOWORK=off go vet ./...`
- `gofmt -l .` (prints nothing)
- `GOWORK=off go build -o bin/biv-core ./cmd/biv-core`

Tests synchronize on events and channels with bounded contexts; no polling
sleeps. Local HTTP fixtures are not evidence of live account acceptance. Never
expose credentials in code, tests or logs.

## Language

Product commands, errors, code comments and docs are written in English first.
Korean translations (`.ko.md`) sit beside some English docs and follow them.
`README.ko.md` is published with the English README, which links it; it links
only published English docs. The other `.ko.md` translations stay out of the
public release, so no English file links or mentions them.
