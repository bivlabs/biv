# Plan entry

Biv's Plan CLI requests `observe_workspace: true`. Biv Core observes
bounded direct entries once at admission and commits the observation with the
first run event. This avoids changing a retried request when the directory,
clock or inspection result changes.

`protocol.DecodeRecceEntry` combines that first event with its exact original
intent receipt. It exposes these interview paths:

- Human, first root run, empty directory: establish purpose and outcomes.
- Human, first root run, existing entries: establish why this session was
  opened and what was missing while continuing the existing project.
- Agent or delegated work: use a short task brief and resolve blocking gaps.
- Later run in the same session: continue without repeating the full interview.
- No recorded caller: say so; do not invent a person or agent identity.

The client instructions require using the original request and available
history before asking. Technical judgment remains with Biv; questions about
a human preference explain a concrete case, trade-offs and the user experience.
When such a question offers options, its prompt explains the decision's effect,
the recommendation and its reason. The recommended option comes first; each
description gives its benefit, drawback and practical limit or uncertainty.
Technical implementation choices stay with Biv. Costly-to-reverse choices
are explained through cost, limits or the difficulty of moving later, without
invented thresholds. A preference answer does not grant execution authority.
If the inline card cannot show the complete question or all descriptions, it
points to `/questions`; the existing full-question view keeps every option's
description available for reading before an answer.
Relevant external research uses actual source/browser tools. Side
investigations must return to the original intent.

On an engine offering investigation commands, ordinary Plan uses the current
command authority to inspect machine, device and environment facts itself.
The request records `investigation: true`; file and memory writes stay off.
The client does not label this path read-only. Commands are real effects and
remain subject to authority and action policy. Goal-owned reviews and memory
work do not acquire this marker. Older engines retain their read-only path.
For bounded tool results, follow the returned cursor, source digest or retained
output reference. Skipped data is incomplete, not absent. Recover internal
failures within scope instead of asking the user to move files, clear caches or
run an available command. Never rerun an effectful command merely to recover
its output or bypass an actual authority denial.

Plan reads what a message asks for. A message that only asks for an
explanation or information, about the project, an earlier result or a failure,
is answered without a plan block. A request to make, change or fix something
ends with a plan sized to the change.

The folder observation does not recursively inspect a repository. A bounded,
incomplete count is not a full inventory. The intent panel's later live
inspection is distinct from the immutable admission observation.

Reports put the requested outcome and its observed results before files and
commands. A proposal never claims that its proposed work already happened.
Small changes and information-only replies stay proportionate.

These are data and application-policy contracts, not proof that a particular
model followed an interview or that a task was accepted. The closing intent
comparison and goal policy enforce their own recorded-evidence contracts.
