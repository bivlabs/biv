# Biv terminal screen

Run `biv` in a project folder to open the most recently updated conversation in
that folder, or a new one when it has none. When Biv Core restarts or setup
renews Biv's registration, reopening Biv in the same folder lets you continue
the conversation you started there. Input and output must
both be terminals. `--workspace PATH` selects an absolute workspace instead.
Starting in the home folder, its parent or the filesystem root uses `~/Biv` so a
request does not accidentally work on the whole home folder. `-c` or `--continue`
does the same as a bare `biv` and is kept for scripts.
`-r` or `--resume` opens the list of this folder's conversations to pick one. `--session ID` opens that
conversation in this workspace. There is no switch to an older screen.

## What Biv does along the way

One Biv owns what you asked for. It checks the result directly, in files, a
real browser or apps on this Mac, and tells you what changed, what it checked
and what it couldn't check. It handles technical decisions on its own and asks
only when a choice or approval is yours ([safety and approvals](safety.md)).

- **Subscriptions and limits in view.** Connect ChatGPT, Claude or both
  ([sign-in](auth.md)); with both, the work can move to the other one when one
  runs low, once you agree. Remaining usage and reset time sit in the footer
  and in `/limits`.
- **Steer or queue anytime.** Press **Enter** while Biv works to change
  direction, **Tab** to save your next request, or close the window while the
  work keeps running.
- **Conversations you can search and save.** Each folder keeps its
  conversations: **Ctrl+R** to switch, **Ctrl+F** to search, **Esc** twice to
  go back or try again, `/export` to save.
- **Skills.** 20 built-in skills, joined by your own ([skills](skills.md#on-the-screen)).

## Connection

`biv setup` records the data directory and private delivery paths in
`runtime.json`. The screen initializes and attaches on `core-rpc.sock`, using
`rpc_capability_file` for the working connection. The separate
`rpc_management_capability_file` is for sign-in, cancel-sign-in and sign-out on short connections to the same socket;
it is never a fallback for starting or reading a conversation. Each file is
private to the user and bound to the exact socket. An explicit `--core-socket`
selects that endpoint only: pass `--capability-file` for its RPC task delivery
and `--management-capability-file` for account actions. Do not pass HTTP keys.
Headless commands still use the HTTP socket `core.sock` and its own deliveries.

The working connection opens with protocol `biv/1`, takes a snapshot and then
receives changes. On reconnect it asks for missed changes or a replacement snapshot.
The composer keeps its text. Interactive turns use loop rules version 1; the
screen omits the optional budget so Biv can choose it. The footer shows the
active subscription's remaining share only when a reading is available.

## Keys

- **Enter** sends the request, or sends new directions if work is in progress.
  **Tab** while work runs saves the draft for next; in an empty box it takes the
  newest saved request back. **Shift+Enter**, **Alt+Enter** or **Ctrl+J** adds a
  line. **Ctrl+V** pastes text or attaches an image when upload is available.
  **Ctrl+Z** undoes the last edit or a draft cleared with Esc. **@** followed by a
  few letters picks a file or folder in this folder.
- In an empty box, **↑ / ↓** moves through the conversation and **Alt+↑ / Alt+↓**
  jumps between your own requests. **Ctrl+O** shows the focused item's details;
  **Ctrl+P** opens the result when an open hint is present. **Ctrl+F** finds
  words in this conversation; **Ctrl+Y** copies the focused answer or request.
  **Esc** twice in an empty box goes back to an earlier request or tries the last
  one again.
- On a waiting card, **Enter** answers or approves, and **Esc** skips or denies.
  Allowing an action takes a second Enter, except allowing Biv to send something
  out. While Biv is using the computer, **Esc** first pauses that; with no card
  or overlay open, it then offers to stop the current turn.
- **Ctrl+N** starts a conversation. **Ctrl+R** lists conversations; type to filter,
  use the arrows and Enter to open one. **Ctrl+C** twice stops the work and leaves
  Biv. **Ctrl+L** redraws the screen. **?** in an empty composer opens help.
- The screen is inline by default: finished items go to terminal scrollback.
  `BIV_SCREEN=full` uses the alternate screen. `BIV_MOTION=off` or
  `REDUCED_MOTION=1` disables motion; `BIV_THEME=light` or `dark` overrides the
  detected background; `NO_COLOR=1` selects the colorless presentation.

## Commands

Type `/` to see the commands.

| Command | Effect |
| --- | --- |
| `/new` | Start a conversation in the launch folder. |
| `/resume` | Find and reopen a saved conversation. |
| `/stop` | Stop work on the current turn. |
| `/login` | Connect a subscription. |
| `/logout` | Disconnect a subscription. |
| `/limits` | Show subscription windows, remaining amounts and known reset times. |
| `/model` | Choose which plan answers this conversation (let Biv choose, ChatGPT, or Claude). |
| `/export` | Save the conversation as a private file in the launch folder: readable Markdown, or JSON lines when Biv Core does not offer the readable export. |
| `/language` | Show the language; add `en` or `ko` to change it. |
| `/help` | Show available commands and keys. |
| `/quit` | Close the screen without stopping work. |

## How it is checked

`internal/screen/testdata` contains expected terminal frames. Tests render a
known state and compare the text, including English and Korean at 80×24,
120×36, 68×24 and 52×12. Separate styled frames check light, dark, 256-color
and no-color output. Key sequences and a controlled clock test card safety
without relying on wall-clock delays.

`internal/screen/conn` replays JSON-lines conversations from
`core/protocol/testdata/flows` across in-memory connections. It compares
outgoing calls and feeds the recorded replies and notifications through the
client and reducer. Screen tests use those changes to check what appears after
approvals, errors, dropped connections and resumed work. CLI startup tests
check endpoint selection and the two credentials without using a real profile.
