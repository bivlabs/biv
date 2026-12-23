# Install and remove Biv

## Install

One line installs Biv and Biv Core on a Mac with Apple silicon:

```sh
curl -fsSL https://github.com/bivlabs/biv/releases/latest/download/install.sh | sh
```

It downloads the release's four signed programs (`biv`, `biv-core`,
`biv-computer` and `biv-video`) from GitHub, checks each one against the
release's pinned inventory and its Developer ID signature record, and puts them
in `~/.biv/bin`. It adds that folder to your `PATH` with marked lines in your
shell start-up file. When you run it in a terminal, it goes straight on to
`biv setup`.

The installer and setup print one line for each step as they work, in the
language your Mac prefers (else `LC_ALL`, else `LANG`): Korean, or English
for any other. `BIV_INSTALL_LANG=ko` or `BIV_INSTALL_LANG=en` chooses it for
both:

```sh
curl -fsSL https://github.com/bivlabs/biv/releases/latest/download/install.sh | BIV_INSTALL_LANG=en sh
```

## Build from a clone

With Go 1.26 or newer you can build from a clone instead:

```sh
git clone https://github.com/bivlabs/biv
cd biv
GOWORK=off go test -race -shuffle=on -count=1 -timeout 20m ./...
GOWORK=off go vet ./...
gofmt -l .
GOWORK=off go build -o bin/biv ./cmd/biv
(cd core && GOWORK=off go build -o ../bin/biv-core ./cmd/biv-core)
```

That builds `biv` and `biv-core` only; the installer above also includes the
signed Mac control and video programs `biv-computer` and `biv-video`. Then run
`bin/biv setup`.

## What setup does

`biv setup` does the whole first run in one pass:

1. Finds `biv-core` next to `biv`, then on your `PATH` (`--biv-core PATH`
   points it somewhere else), starts Biv Core and connects Biv to it, for any
   folder you open Biv in.
2. Registers the 20 built-in skills and checks that Git is there to undo file
   changes. If it is missing, setup offers to open Apple's installer for the
   free Command Line Tools.
3. Offers to sign you in to ChatGPT, in your browser.
4. If [Claude Code](https://code.claude.com) is installed, shows Anthropic's
   terms and connects your Claude subscription once you agree; if it is not,
   prints where to install it. If yours is too old for the Claude models Biv
   uses, prints the command that updates it.
5. Gets the rest ready: it checks that Biv can use apps on this Mac, fetches
   the browser and tool runners Biv uses, downloads Python for calculations
   when this Mac has none, prepares code checks for the language of the folder
   you run it in, adds Tab completion for `biv` to your shell once, and has Biv
   start when you log in so reminders run while the window is closed.
6. Prints a summary of what's ready and what's left.

Running it again is safe. If Biv tells you its connection is ending, leave Biv
and run `biv setup` again. Signing in later and the sign-in screens are in
[Sign-in](auth.md); setup's options are in the [CLI contract](cli.md#setup-biv-setup).

## Update

Close Biv and run the install line again. It replaces the four programs and
runs `biv setup`, which restarts Biv Core on the new version. Your
conversations, memory, sign-ins, settings and drafts stay.

The models set for each kind of work stay too, even when a newer setup would
choose others. To take the ones setup chooses now, clear them and run setup:

```sh
echo '{"slots":[]}' | biv models slots set
biv setup
```

That also clears the ones you chose yourself. To change only some, see
[Model presets](cli.md#model-presets-biv-models).

## Where things live

| What | Where |
|---|---|
| The four programs | `~/.biv/bin` |
| Biv Core's data: conversations, memory, sign-ins, what setup downloads | `~/.biv/core` |
| Biv's settings | `~/.biv/settings` |
| Unsent drafts | `~/.biv/drafts` |
| The skill pack | `~/.biv/skills` |
| Outside `~/.biv`, because macOS keeps them there | the marked lines in the shell start-up file; one login item |

Biv itself keeps none of your credentials: your sign-ins are Biv Core's.

## Start at login

Setup has Biv start when you log in to your Mac, so reminders run while Biv is
closed. `biv setup --login-start off` turns that off and later setups keep it
off; `biv setup --login-start on` turns it back on.

## Look

- `BIV_THEME=dark` or `BIV_THEME=light` overrides the detected background.
- `BIV_MOTION=off` turns motion off.
- `NO_COLOR` shows the screen without colors.

The screen's other settings are in [The screen](tui.md#keys).

## Trouble

Run `biv setup` again, or `biv setup --repair` to restore missing parts.
`biv doctor` checks your installation and Biv Core without changing anything;
see [Doctor](doctor.md).

## Remove Biv

1. Run `biv setup --login-start off`, so Biv no longer starts when you log in.
2. Run `biv-core stop`, so Biv Core is no longer running in the background.
3. Delete `~/.biv`. This deletes the programs and, with them, your
   conversations, memory, sign-ins, settings, drafts and the skill pack.
4. Delete the lines Biv marked in your shell start-up file: each block starts
   with a line beginning `# >>> Biv` and ends with a line beginning `# <<< Biv`.
   Delete the marker lines too. They put `~/.biv/bin` on your `PATH` and add Tab
   completion for `biv`.
