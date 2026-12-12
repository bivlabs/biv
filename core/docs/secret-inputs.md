# Private terminal input

Verification of private terminal input uses synthetic values and isolated processes, not real credentials.

The scope is password/PIN/passphrase input to an explicitly selected running
core PTY. It is not a general model question, a credential-store mutation, or a
secret value returned to the model. Ordinary `ask_user` answers remain ordinary
durable input. The private terminal path must not use `Input.Data`, because the
ordinary process input queue deliberately journals those bytes.

The core issues a two-minute prompt occurrence bound to process ID, owner
run/session/workspace, current process event sequence, and a digest of retained
prompt output. It must verify a live, non-echoing canonical terminal and no
pending ordinary input. The final send revalidates that exact occurrence and
terminal state immediately before a serialized stdin write. A changed target,
echo state, output sequence, expired occurrence, or stopped process is refused.

Input is one UTF-8 line of at most 1023 bytes without control characters. It is sent directly,
with an explicit Enter, outside the ordinary durable queue. The macOS canonical
input bound must be respected, including the terminating newline. A receipt
records only the request/occurrence identity and attempted/written/failed state.
Written means accepted by the stdin write, not successful authentication.
Values and value hashes must not enter request receipts, process events, model
messages, drafts, history, follow-up queues, CLI arguments, or retry buffers.

The client masks the private field and owns a separate ephemeral buffer. Closing
or cancelling the field clears it; submission removes it from UI state before
the network call. The transfer buffer is cleared when the call settles.
An uncertain outcome is inspected by request ID without resending the value.
The core never replays private input after a restart.

The ordinary process-input path refuses narrowly recognized password,
passphrase, and PIN prompts when terminal echo is disabled, before journaling
incoming data. It must not broadly break raw terminal applications merely
because their echo flag is off. Unknown prompts can use the explicit private
input control. No implicit prompt recognition is permission to send a value.

The destination program controls what it later prints. The private channel
does not claim to conceal arbitrary output that a program intentionally
derives from a supplied value. The implementation and tests must prove that
the transport itself does not journal or echo input.

Native references:

- `https://github.com/apple-oss-distributions/xnu/blob/main/bsd/sys/tty.h`
- `https://github.com/apple/darwin-xnu/blob/main/bsd/sys/ttycom.h`
- `https://pkg.go.dev/syscall?GOOS=darwin`

Tests use synthetic values and isolated PTYs only.

## HTTP and client controls

- GET `/v1/processes/{id}/secret-prompt` issues a fresh occurrence and invalidates
  an older unsubmitted occurrence. The response contains `id`, `process_id`,
  `owner`, `sequence`, `sha256`, base64 `preview`, and `expires_at`.
- POST `/v1/processes/{id}/secret-input` accepts `request_id`, `prompt_id`,
  `sequence`, `sha256`, and base64 `data`. The value is transferred once and
  cleared. The response is a `secret_input` process event.
- GET `/v1/processes/{id}/secret-receipts/{request}` reads delivery metadata.
  It never replays input. Reusing a private request ID for another send conflicts.

The metadata event's `secret` contains request/occurrence IDs, the original
prompt sequence/digest, and `state`: `attempted`, `written`, or `failed`.
It contains neither the value nor its hash. An `attempted` receipt after a
failure or restart remains uncertain. A second private entry requires new
terminal output after the preceding attempt, so a stale password prompt cannot
immediately accept another value.

The current platform is macOS, matching the existing PTY implementation.
The core checks `ECHO`, `ICANON`, and input flags that would strip bytes or
translate the terminating newline. Private writes serialize with ordinary
stdin writes and have a bounded write deadline. Raw terminal applications
continue to use the ordinary input path.

Biv opens the control with `/secret PROCESS_ID`, or `p` on an explicitly
selected process in `/processes`. The field never uses the ordinary composer.
Enter sends once; Ctrl+U clears; Escape discards; Ctrl+R reads current target
and receipt metadata; F2 shows full target details and prompt output after
clearing the field. Terminal focus-loss notifications also clear it. The
terminal must support those notifications; explicit close/cancel always clears.

`biv secret prompt PROCESS` and `biv secret status PROCESS REQUEST`
expose safe metadata for headless inspection. Secret values have no CLI argument
form. A normal draft remains separate and can be restored after reopening.
