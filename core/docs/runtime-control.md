# Runtime instructions and persistent processes

These are additive v1 capabilities. They do not change a run's provider, model,
authentication, permissions, deadline or turn limit.

## In-flight instructions

```sh
biv-core steer --request-id update-1 --text 'Use the revised requirement.' "$RUN_ID"
biv-core steer --request-id update-2 --stdin "$RUN_ID"
```

`POST /v1/runs/{id}/instructions` accepts `request_id` and `text` (at most 64 KiB).
HTTP 202 returns the durable queue event's run ID, request ID and sequence.
Identical retransmission returns that receipt without duplication; changed
content under the same ID is a conflict. New input after terminal settlement is
a conflict. At most 64 inputs may be pending, with 1 MiB total instruction text
per run.

`instruction_queued` means accepted, not executed. `instruction_applied` adopts
the user message into durable context before the next model request. It does not
prove provider receipt or task success. The current provider call is not
cancelled. Every tool result in its batch is recorded before the new instruction.
If instructions arrive at natural completion, an atomic queue/settlement check
continues within the remaining turn budget instead of losing the input.

Failure, cancellation or a turn limit may leave accepted input unapplied.
It remains visible in the journal and is retained by an explicit continuation,
including after restart. There is no automatic restart or tool replay.

POST `/v1/sessions/interrupt` (Biv's Esc) and `/v1/sessions/dequeue`
(Alt+Up) hand back what the owner queued that the session has not used: the
running run's unapplied instructions (`instructions_withdrawn`; they never enter
context) and follow-up entries that have not started, in the order they were
queued. Interrupt then stops the session's running run.

## Pipe process sessions

An active run with `allow_exec` can start a process. Models receive
`process_start`, `process_read`, `process_wait`, `process_input` and
`process_cancel` alongside `run_command`. Tool access is restricted to the same
session and the current run must explicitly have exec permission.

```sh
biv-core process start --run-id "$RUN_ID" --request-id server-1 \
  --timeout 900 -- /path/to/server --port 8080
biv-core process list
biv-core process status "$PROCESS_ID"
biv-core process attach --after "$LAST_SEQUENCE" "$PROCESS_ID"
biv-core process write --request-id input-1 --text 'literal input' "$PROCESS_ID"
biv-core process write --request-id eof-1 --eof "$PROCESS_ID"
biv-core process cancel "$PROCESS_ID"
```

`biv-core run` is one-shot, attached or detached: it sets
`end_processes_with_run`, so `biv-core process start` needs `--keep` for a
process that must outlive that run.

These are pipes, not PTYs; no screen snapshots, resize or terminal key protocol
is implied. `--text` is literal and does not append a newline. `--stdin` reads
arbitrary bytes. `--eof` follows those bytes in the same FIFO.

| Method and path | Contract |
| --- | --- |
| POST `/v1/runs/{id}/processes` | `request_id`, `argv`, optional `timeout_seconds` (1..86400; omitted or 0, no deadline), optional `keep`; returns process record |
| GET `/v1/processes` | Process records |
| GET `/v1/processes/{id}` | Current record |
| GET `/v1/processes/{id}/events?after=N` | Independent-cursor NDJSON replay/follow |
| POST `/v1/processes/{id}/stdin` | `request_id`, base64 `data`, optional `eof`; durable input receipt |
| POST `/v1/processes/{id}/cancel` | Cancellation requested, not proof of observed termination |

The core owns each process, not the submitting HTTP request. Disconnecting an
observer does not kill it. With `runtime.process-lifetime.v1`, a normal end of
the originating run stops it when the run's request sets
`end_processes_with_run` (a one-shot client), a goal owns the run, or the run
is a delegated task or graph child, unless the process was started with
`keep: true`; the record shows `keep`. Any other run (an interactive session's)
leaves its processes running after a normal end so later runs of the session
can use them. A start that races that end is refused unless it keeps. Its
optional deadline (`timeout_seconds` 1..86,400; without one, as for a model's
`process_start` that omits it, the process runs until it exits), explicit
process/origin-run cancellation, failed originating run or normal core shutdown
terminates it, kept or not. Pipe processes and `run_command` get
`PYTHONUNBUFFERED=1` unless the environment already sets it, so Python output
reaches the journal as it is written; a PTY's Python output is line-buffered
already and gets no such variable. A PTY keeps the output of a process that
exits at once: the engine holds the terminal until the process has ended, so
the process's exit waits until the engine has read what it wrote. The manager allows at most 64 active processes. A run with exec
permission hears about each running process of its session at ten minutes,
then every thirty (a `process_notice` event before the turn: its ID, command,
age and how to stop it). Command execution is not an OS sandbox.
The built-in provider credential environment variables are excluded, as for
`run_command`; other inherited environment remains part of trusted execution.

POST `/v1/shell` runs a command the owner typed (Biv's `!`) with the owner's
`$SHELL -c` (else `/bin/sh`) in the workspace. It belongs to no run (owner
`shell`): no deadline, stdin closed at once, run cancellation leaves it alone,
and no run hears about it; process cancellation stops it. Its result reaches a
model only when a later request names it in `shell_results`; Biv does so for
`!`, never for `!!`.

Each process has a separate private journal. Output is base64 bytes tagged
`stdout` or `stderr`, ordered by core observation. Each observer owns its cursor;
one observer never consumes another's output. Retention is bounded to 1 MiB,
with a durable `output_truncated` notice and dropped-byte counter.

Stdin has a 16-item FIFO, 64 KiB per request and 1 MiB total per process.
`input_queued` is durable admission; `input_written` confirms the write returned,
not that the child interpreted it. Failed/partial delivery is explicit and is
never automatically replayed. An accepted EOF prevents later new input.
Identical start/input IDs suppress repeated effects.

Terminal state is `completed`, `failed`, `cancelled` or `interrupted`; exit code
is nullable until known. CLI `attach` succeeds only for `completed`. Signals
target the process group, not arbitrary descendants that deliberately escape
it. Abrupt daemon failure does not promise operating-system process death or
reconnection: restart marks unfinished records `interrupted`, preserves output
and unknown input, and never respawns commands or signals an old PID blindly.

## Evidence

The instruction regression run passed core and real Unix-socket CLI tests with
race detection and shuffled order. It covered duplicate admission, final
settlement, intact tool batches and pending-input restart continuation.
Process tests use real OS processes, binary stdin/stdout, independent cursors,
nonzero exit, cancellation, restart records and the public CLI after normal run
completion. These checks do not use provider accounts.
