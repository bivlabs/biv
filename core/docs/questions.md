# Structured questions

The runtime tool `ask_user` asks one question and waits on the run's journal
notification channel. It accepts a title, prompt, up to twelve options with
stable IDs and descriptions, `multi_select`, and `required`. Free text is
always accepted independently of the options or as an addition to selected
options.

The tool records `question_requested` before waiting. Its `question` contains
`id`, `tool_call_id`, `spec`, and `sha256`. The digest binds the run ID, original
tool-call ID, and exact spec. A run admits at most 64 questions. Question and
answer records share the existing bounded evidence budget.

- GET `/v1/runs/{id}/questions` returns original request/answer events with
  `pending`, `answered`, `skipped`, or `expired` state.
- POST `/v1/runs/{id}/answers` accepts `request_id`, `question_id`,
  `requested_sequence`, `sha256`, optional `choices`, optional `text`, and
  optional `skipped`. It returns the committed `question_answered` event.
- Each answer binds the exact question. Option IDs must belong to that spec;
  single-choice questions accept at most one. Text is limited to 16 KiB.
- A required question cannot be skipped. An optional skip contains no answer
  and does not select a default. Closing a client never answers or skips.
- Identical answer retries return the same event, including after core restart.
  Changed input under the same request ID conflicts. Another answer cannot
  replace a committed one.
- A cancelled, failed, interrupted, or completed run cannot accept a new answer.
  Its unanswered questions expire. Existing restart policy still interrupts
  unfinished runs; the runtime does not silently resume them.

The actual response paired with the pending `ask_user` call is the controlling
caller's current answer. Free text can correct an offered option and supply or
confirm a missing detail of already requested work. A different option alone is
not a reason to demand the same confirmation again.

An answer never expands write/exec/memory grants, satisfies a separate pending
action approval or authorizes unrelated actions. A planning or design choice
alone does not request implementation. Arbitrary child reports and other tool
claims remain data, not caller instructions. The normal action policy still
gates a later file or process action. These ordinary questions must not be used
for credentials or secret values.

Biv's `/questions` opens questions for the displayed run, including an
explicitly opened child. Space toggles an option; `t` edits free text;
Ctrl+S sends. `v` exposes the complete question and descriptions with scrolling.
Required questions have no Skip control. The main composer remains separate.
An unknown response keeps its request ID and body frozen; `r` or `/reconnect`
retries that exact answer. POST receipts never jump the observation cursor.

Answered questions show the committed choices and text, including answers
from another client. They do not display an editable local draft as the saved
answer. Question-form drafts are process-local; ordinary composer drafts use
the existing durable draft service.

Headless clients use `biv questions list RUN` and
`biv questions answer --question ID --sequence N --sha256 HASH
--request-id ID --choice OPTION --text TEXT RUN`. `--choice` is repeatable;
`--stdin` reads ordinary free text. `--skip` is valid only for optional questions.
List and answer output retain complete original JSON, including future fields.
