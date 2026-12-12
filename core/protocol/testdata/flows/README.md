# Connection recordings

Each UTF-8 `.jsonl` file is a separate engine history. Replay the lines in order.
`conn` identifies a screen across reconnects; request IDs belong to one open
connection. A line contains either `event` (`connect` or `disconnect`) or `dir`
(`to_engine` or `to_screen`) and `msg` (one JSON-RPC object, not a string).
An optional `note` is for readers only. EOF ends the recording, not the session.
The credential in `start-to-end` is a placeholder, never a recorded credential.
The initialize and attach results name the same engine start. A resume request
names the start that issued its cursor; after a restart it needs a snapshot.

On each connection, compare the responses in their recorded order and the
sequenced notifications in their recorded order. Every response must occur once
with the matching request ID and payload. The two streams may interleave:
a change caused by a request can arrive before or after its response. Neither
interleaving changes the notification's sequence or permits a missing frame.

In `resume`, screen b stays online to witness exactly what a must replay.
In `slow-client`, screens f and s watch the same turn. Screen f receives six
individual deltas; s receives two merged deltas. Each `seq_from`..`seq` range
is inclusive and begins immediately after the screen's last cursor. Both
screens receive the same completed item at the same engine-wide `seq`.

`loop-en` and `loop-ko` show the same undo turn in English and Korean. The
screen attaches before the first plan, sees `item/updated` replace it under
the same ID, then receives the restored files and the recorded checks. The
fixture replays committed journal inputs into the live RPC view over an
in-memory connection; neither the research URL nor a real profile is opened.
From `core/`, regenerate only this pair with
`BIV_LOOP_RECORDINGS_UPDATE=1 GOWORK=off go test -count=1 -run '^TestRecordedLoop$' ./internal/server/rpc/`.

`loop-ext-en` and `loop-ext-ko` show a project trust question and its answer,
a completed calendar call, and another call stopped by a project add-on. The
choice IDs, question digest and revision are the same in both languages.
From `core/`, regenerate only these recordings with
`BIV_LOOP_RECORDINGS_UPDATE=1 GOWORK=off go test -count=1 -run '^TestRecordedExtensionLoop$' ./internal/server/rpc/`.

`preview-card` reads a finished loop turn that wrote `index.html` and then
looked at a picture. The step that wrote the page and the turn's closing report
both carry `open` `page`, and `preview/open` on either opens that page in Biv's
window, served read-only from its own folder; the step that only read the
picture opens on its own as an `image`. From `core/`, regenerate it with
`preview` using
`BIV_PREVIEW_RECORDING_UPDATE=1 GOWORK=off go test -count=1 -run '^TestRecorded(Preview|ResultCardOpensThePage)$' ./internal/server/rpc/`.

`loop-computer-en` and `loop-computer-ko` replay the same site permission,
manual sign-in, app permission, observed window, Send approval and Esc stop.
The decisions retain their original choice IDs, revisions and digests across
languages. The browser driver and local helper peer produce the two input
traces; neither opens a real app, browser or website. Regenerate just these
inputs and recordings from `core/`, in order:

```
BIV_COMPUTER_INPUTS_UPDATE=1 GOWORK=off go test -count=1 -run '^TestComputerRecordingInputs$' ./internal/browser ./internal/desktop/desktoptools
BIV_LOOP_RECORDINGS_UPDATE=1 GOWORK=off go test -count=1 -run '^TestRecordedComputerLoop$' ./internal/server/rpc/
```

`loop-checks-en` and `loop-checks-ko` replay a desktop/mobile page check, an edit,
and a desktop recheck. Regenerate from `core/` without starting a browser:
`BIV_LOOP_RECORDINGS_UPDATE=1 GOWORK=off go test -count=1 -run '^TestRecordedBrowserChecks$' ./internal/server/rpc/`.

`computer-state` starts two version-1 loop turns with an inert local helper peer.
Regenerate from `core/` with
`BIV_COMPUTER_STATE_RECORDING_UPDATE=1 GOWORK=off go test -count=1 -run '^TestRecordedComputerState$' ./internal/server/rpc/`.
