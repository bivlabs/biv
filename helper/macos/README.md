# biv-computer for macOS

`biv-computer` is the program Biv uses to see and control Mac apps. It is a
plain executable that sits beside `biv` and `biv-core`; there is no app to
install or allow. The screen starts it as its own child when a conversation
wants the computer, and it ends with the screen.

The same package builds `biv-video`, the program the engine starts to look at
a video. It gets the open file as descriptor 3 and `--type`, `--count` and an
optional `--start` and `--end` as arguments, and writes one JSON reply: `ok`
with the duration, the actual time of each moment and up to 2 JPEG sheets of
9 moments, or a refusal kind. It reads with the Mac's own frameworks, opens no
path, needs no permission and shows no window.

`task/begin` shows the control banner and enables Esc until `task/end`, including
between requests. Both methods take no parameters and return `{}`. Without
these calls, monitoring lasts for each observation, resolution or action.
Esc stops control. Other key presses and mouse button presses yield to the user
only during an action; moving the pointer or scrolling never stops control.
Ending a task does not clear a stopped connection.

Every action needs its target app in front. The person usually answers Biv in
the terminal, so before an action the program brings the target app forward:
first through the accessibility frontmost attribute, then, if the app is not in
front right after it, by activating the app, and then it waits up to 2 seconds
for macOS to announce it. A target still not in front refuses the action with
the kind `not_in_front`. An app Biv never controls is never brought forward.
After the action, the terminal the target came forward over is brought back, so
the person's next keys reach Biv and never the target; a person who moved to
another app meanwhile keeps it. While secure keyboard entry is on (a focused
password field, or the setting some terminals offer), macOS keeps Esc from the
program, so no event is posted and the action is refused with the kind
`secure_input`; this is checked before every posted event, after the target is
in front, since a terminal's own setting lets go once another app is. A refusal
carries its kind in `data.refused` and the person's words in `data.message`; the
menu-bar Stop still works.

Drag is switched off until it is seen to work on a real Mac: `drag/resolve` and
`window/drag` answer method-not-found, which Biv Core reads as "can't drag on
this Mac yet". Posted events go to one app and never move the system pointer, so
a system drag may do nothing or stay open until the person's next real click.
While a drag runs, the held button is let go on a normal exit and on SIGTERM,
SIGHUP and SIGINT; a crash or a kill leaves the target app mid-drag until the
person clicks.

Each accessibility request that reads waits at most half a second, so a hung
app can neither hold the person's keys and clicks nor stretch an observation. A
call that acts (press, set a value, focus) waits up to 5 seconds; one that runs
out of time may already have acted, so it fails as sent with its outcome
unknown, not to be repeated before observing again.

macOS holds the terminal app Biv runs in responsible for this program, so
Accessibility and Screen Recording are granted to that terminal app.

## Starting and connecting

The screen runs `biv-computer --data-dir ABS --token-file ABS/helper/token`
(optionally `--language ko|en`) with fd 3 the read end of a pipe whose only
write end the screen keeps; when that pipe ends, the program leaves. The token
must be the selected profile's. The program connects to `helper/helper.sock` in
that data directory and sends nothing, not even the token, until the socket's
peer is the same user's `biv-core` beside its own executable.

Its `helper/hello` names the apps it runs inside, from itself outward with the
terminal app last; Biv never controls those. Where the process ancestry reaches
no app (a terminal whose shells come from its own server), the app of the
process macOS holds responsible for this program is the terminal, if that
process started before this program. Biv also never controls an app whose bundle
ID followed by `.` begins a host's (the app of a terminal whose shells run under
its own server app), nor the common terminal apps and code editors, wherever it
runs. Where it
cannot serve, it refuses instead (`remote_login`, `multiplexer`, `no_terminal` or `stop_key`), waits for
the acknowledgement and leaves. `biv-computer --placement` prints the same
judgment as one JSON line, `{"core_beside":true,"hosts":[...],"placement":"ok"}`
or a refusal, for setup. `core_beside` says whether a `biv-core` file sits
beside the program (a file check only; an older program leaves it out).

Exit codes: 0 when the pipe or the engine's socket closed, a refusal was
acknowledged or `--placement` printed; 1 a failure; 2 a bad start (arguments,
or fd 3 is not a pipe); 3 it left after a grant because the Esc stop could not
be made in this process; 4 the Biv Core it reached, or would reach, is not the
one installed beside it (the reason is on stderr; starting again cannot help).

For development, run `swift build && swift test` with the macOS Command Line Tools. The tests
use the engine's transcript and synthetic elements, not a live desktop.
`./build.sh` builds `./biv-computer` and `./build.sh biv-video` builds
`./biv-video`; `--unsigned PATH` writes it to a new path for the release
script to sign.

## Release

A release is four signed programs for Apple silicon, `biv`, `biv-core`,
`biv-computer` and `biv-video`, each in its own `<program>_darwin_arm64.tar.gz`, with
`SHA256SUMS`, `inventory.json` and an installer that pins the inventory.
On the signing Mac, with the Developer ID Application certificate in the
keychain:

```sh
export BIV_RELEASE_IDENTITY='Developer ID Application: NAME (TEAMID)'
export BIV_TEAM_ID=TEAMID
./release.sh RELEASE_DIR INSTALLER
```

It builds the four programs, signs each with the hardened runtime under its
own name, packs them, and checks every asset as the installer will: a valid,
unaltered Developer ID signature of `BIV_TEAM_ID`. It writes `inventory.json`
and `INSTALLER` (outside `RELEASE_DIR`) only when all four pass, and never
overwrites an earlier release. `--dry-run` prints the commands instead.
Before signing, `release.sh` strips the Swift programs' debug symbols. It stops
if a signed program contains the path to the build folder or the home folder.
Before packing, it runs the tests of Biv Core's document readers in a binary
signed as the programs are, and a failure stops the release: the hardened
runtime kills a program that runs code it made itself, which an unsigned test
never shows.
Publish `INSTALLER` as the release asset named `install.sh`, beside the
release's other assets: the install line fetches it from
`https://github.com/bivlabs/biv/releases/latest/download/install.sh`.

By default nothing leaves the Mac: the signature carries no secure timestamp
and `inventory.json` records `"notarization": "not_submitted"`. `--timestamp`
asks Apple's timestamp server, and `--notarize PROFILE` (with `--timestamp`)
submits the programs to Apple's notary service with the credentials stored by
`xcrun notarytool store-credentials PROFILE`, then records `accepted`.
