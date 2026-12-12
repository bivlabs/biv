# Command discovery

`biv help` lists CLI commands and examples. `biv help COMMAND` shows a
command's argument shape and example. Existing `COMMAND -h` and
flag-bearing `COMMAND MODE -h` retain their detailed parser flag help.
A wrong option is said once, in Biv's words, with the help topic that
lists the command's options, such as
`unknown option --nope; use 'biv help status'`; the option parser prints
nothing besides it.

On the terminal screen, type `/` to see its commands; the list narrows to the
names that start with what you typed. **↑ / ↓** picks one, Enter runs it and
Esc clears the line. Only `/language` takes a word after it (`en` or `ko`).
The screen's commands are listed in [the screen guide](tui.md#commands).
Everything else, such as what Biv remembers, skills or keeping pictures on
this computer, has no command: ask Biv in plain words.

Commands and skills remain separate. CLI `skills list` and `skills get`
inspect runtime skill revisions. `run` and `plan` select a skill with
`--skill` by name, `scope/id` or exact `scope/id@sha256`, and still need their
permission grants. Shell completion does not discover or execute skills.

## Offline observations

```sh
biv --version
biv config show
biv --core-socket /absolute/core.sock config show
biv --workspace /core/project --session SESSION config show
```

`biv --version` prints the local Biv identity. A local Go build without a
release version reports `development`, with revision and modified status when
that build information is available. This is not the runtime protocol version.

`config show` emits JSON containing the effective endpoint and its source
(`default`, `registration` or `flag`), public registration metadata, configured
capability paths, current directory, selected TUI workspace/session and display
policy. Configured does not mean verified or authorized.

Explicit sockets ignore runtime registration and stay connect-only. Otherwise,
the registered data directory determines the socket. Only the public
registration is read; executables and capability contents are never opened or
validated by this command. Display values use the TUI's resolver, including
`NO_COLOR` precedence, rather than dumping environment variables.

Help, version, configuration and completion do not prepare or contact a
runtime, create configuration, read private delivery contents or submit tasks.
Configuration reports invalid public registration as an error. Diagnosis and
repair are separate operations.

## Shell completion

Generate a script for the shell you use:

```sh
biv completion bash
biv completion zsh
biv completion fish
```

For a Bash session, load it with `source <(biv completion bash)`.
For a zsh session with its completion system initialized, use
`source <(biv completion zsh)`. For fish, use
`biv completion fish | source`.
`biv setup` does this once for zsh and bash: it appends one block between
`# >>> Biv shell hints >>>` and `# <<< Biv shell hints <<<` to the end of
`~/.zshrc` (`$ZDOTDIR/.zshrc` when set) or, for bash, to the login file the
installer uses (`~/.bash_profile`, `~/.bash_login` or `~/.profile`), and says
where in one line. The block asks the installed `biv` for its script when a
shell starts, and does nothing when `biv` is missing. In zsh it waits for the
first prompt, after every start-up file has run, so a completion system started
further down those files keeps `biv`'s completion; when zsh's completion system
is off, the block turns it on (`compinit`). Setup changes no other byte of the
file; it leaves alone a file whose block between the markers differs from the
current one, and a linked, otherwise unusual or another user's file, and does
nothing for other shells. To take it out, delete the block, marker lines
included; setup remembers and does not add it again. Biv changes no other
shell configuration file.

The generated script contains catalog literals and shell builtins. Tab does not
run Biv. It completes root commands, connection flags, subcommand modes and
declared static choices. Values for paths, run IDs and dynamic models are free
input. It stops guessing after unsupported flags rather than contacting the
runtime. Existing one-dash and two-dash connection flags are recognized.

## Restore a backup

```sh
biv restore biv-backup.tar.gz
biv restore --json biv-backup.tar.gz
```

A backup file comes from `biv-core storage backup` (Profile backup in Biv
Core's `docs/operations.md`). A backup file is trusted as much as the profile
it came from, so restore only a backup this Biv made. `biv restore` first asks
the Biv Core that `biv setup` registered whether the file can be used, then
brings it back into its data folder and says what came back and what it kept:
anything changed since the backup stays as it is, sign-ins are never part of a
backup, and sites, apps or add-ons you had allowed are asked about again. While
Biv is working on something, nothing changes. Choices setup made on a new
computer, such as model slots, are kept; set your own again with
`biv models slots set`. The kept list names the first three things and how many
more; `--json` prints the full receipt as JSON, every item included.

## Definition and references

`internal/protocol/command_catalog.go` owns descriptions, command names,
argument shapes, examples and static choices. CLI help and shell generation
consume this catalog; the terminal screen does not read it and keeps its own
short command list. Existing handlers
and flag parsers retain authority over execution and validation. Runtime-only
`goal-step` keeps its private invocation contract and is not a discovery entry.

Command metadata, argument filtering and execution are kept separate.

Primary interface references:

- GNU Bash, Programmable Completion:
  <https://www.gnu.org/software/bash/manual/html_node/Programmable-Completion.html>
- zsh, completion widget implementation documentation:
  <https://github.com/zsh-users/zsh/blob/master/Doc/Zsh/compwid.yo>
- fish, `complete`:
  <https://fishshell.com/docs/current/cmds/complete.html>
- Go, `runtime/debug.ReadBuildInfo`:
  <https://pkg.go.dev/runtime/debug#ReadBuildInfo>
