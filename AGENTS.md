# Biv

Biv is a builder client: headless task commands and a full-screen terminal
client. Biv Core owns the execution runtime; Biv talks to it over its
documented Unix-socket API.

This repository holds both. The builder is the module at the root; the engine is
its own module in `core/`, with its own `core/AGENTS.md`. The two modules build
and test independently, so run the checks below from the root and the engine's
own from `core/` (listed in `core/AGENTS.md`; its tests run as three commands).
The root's `go test ./...` does not enter `core/`.

## Ownership

- `cmd/biv`, `internal/cli`: task submission, Plan/Work intent and observation.
- `internal/client`, `internal/protocol`: typed client-side HTTP/JSON boundary.
- `internal/screen` owns the terminal screen on the connection protocol. Its
  `conn`, `view` and `folder` packages stay independent of terminal libraries.
- `internal/clipboard` reads the screen machine's clipboard for Ctrl+V and
  writes the sign-in address to it.
- `internal/computerhost` starts `biv-computer` as the screen's own child for
  the conversation that wants the computer, and ends it with the screen (the
  pipe on the child's fd 3). The child lives only as long as the screen; this
  is no daemon and no supervisor.
- `helper/macos`: `biv-computer`, the macOS program (Swift, `swift test` there)
  that sees and controls Mac apps for Biv Core; it is built and signed with the
  release. The same package builds `biv-video`, which Biv Core starts to look
  at moments of a video it opened.
- `skills/`: the skill pack an installation registers with Biv Core as scope
  `pack`, one `SKILL.md` per folder, checked by `skills/pack_test.go`. Biv
  never reads it at run time.
- `internal/bivhome` owns the one folder Biv keeps on a computer,
  `<home>/.biv`, and the folders Biv decides in it (`core`, `settings`,
  `drafts`, `skills`); every location Biv decides comes from it, and `HOME` is
  its only input. The installer puts the programs in `<home>/.biv/bin`.
- `internal/cli` keeps `~/.biv/settings/skills.json` (the skills
  switched off for the model's own choice) for headless submission.
- `internal/repocheck`, absent from public snapshots because it names what it
  bans: a test that keeps private paths, names and identifiers out of the
  tree. Where it is present, it runs with the rest of `go test ./...`.
- `internal/archtest`: ratchets on the whole tree, `core/` included: Go files
  stay within 600 lines, types within 60 methods, packages within 60 non-test
  files. What is already past a limit is listed in `internal/archtest/ratchet.json`
  with a ceiling that may only fall. Split code instead of raising a ceiling;
  `ARCHTEST_UPDATE=1` lowers ceilings to the current sizes.
- No model adapter, credential vault, refresh, production server, tool executor
  or daemon lifecycle implementation belongs in this repository.
- The builder may require `core/protocol` only through the in-repo
  `replace => ./core/protocol`. It never imports `core` or `core/internal`
  and does not require `go.work`.
- The shared-runtime flow may invoke Biv Core's one-shot `prepare` protocol
  through an explicitly configured executable. This narrow activation path must
  not implement daemonization, instance locks, socket cleanup, authentication or
  a restart supervisor in Biv. Do not guess a sibling checkout, install a
  runtime, or forward arbitrary Biv Core CLI commands. The one exception to
  OS login startup: `biv setup` asks the pinned Biv Core to turn its own login
  item on or off (`biv-core login-start`) for the default data directory; Biv
  writes no login item itself.
- An explicitly selected socket is connect-only unless an exact activation
  target was separately configured. Runtime-launched goal policies use their
  supplied endpoint and capability; they never prepare another runtime.
- In the registered data directory, the screen uses `core-rpc.sock` with the
  RPC task delivery; account changes use the separate RPC management delivery.
  Headless commands use `core.sock`.
  `--core-socket` selects an explicit endpoint.
- Preserve all JSON event payloads, including fields the client does not render.

## Dependencies

- Use the standard library where it serves. Where a verified, permissively
  licensed module serves a feature's quality or upkeep better, use it at a
  pinned version. The CLI and client use only the standard library today.
- `internal/screen` and its subpackages import `charm.land/bubbletea/v2` and `charm.land/lipgloss/v2`
  for the screen, `github.com/alecthomas/chroma/v2` for code highlighting,
  `github.com/yuin/goldmark` for Markdown parsing,
  `github.com/aymanbagabas/go-udiff` for edit diffs and `golang.org/x/text`
  for case folding and Unicode normalization when finding words in a
  conversation. Their transitive dependencies (for example chroma's
  `regexp2`) come with them.
- `internal/attachments` imports `golang.org/x/image/webp` (`golang.org/x/image`)
  to decode static WebP image attachments.
- Tests may use the same modules, for example `github.com/charmbracelet/x/ansi`
  to strip styling.
- List every module added here and in `THIRD_PARTY_NOTICES.md`.

## Checks

Run from the repository root; all four must pass:

- `GOWORK=off go test -race -shuffle=on -count=1 -timeout 20m ./...`
- `GOWORK=off go vet ./...`
- `gofmt -l .` (prints nothing)
- `GOWORK=off go build -o bin/biv ./cmd/biv`

Tests synchronize on events and channels with bounded contexts; no polling
sleeps.

## Language

Product commands, fixed UI labels and docs are written in English first.
Biv's fixed wording and status follow the engine's display language (`ko` or
`en`); changes apply at the next admitted loop turn. The model's own replies
follow the user's substantive input language. Keep command names, paths, code and original
execution records intact; quoted logs and short acknowledgments do not change
the conversation language. Internal work and execution arguments retain the
existing English-work and project-language rules.
Brand names and fixed labels do not replace plain explanations of the user's
experience. Outcome promises, recovery choices and completion comparisons follow
the same user-language rule; internal status terms belong in detailed records.
`README.ko.md`, the Korean README, is published with the English one. The other
Korean translations (`.ko.md`) follow the English docs and stay out of the
public release.
