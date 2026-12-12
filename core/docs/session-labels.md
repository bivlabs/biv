# Session labels and conversation navigation

`GET /v1/sessions/labels?workspace=ABSOLUTE_PATH` returns labels for the
workspace's top-level conversation sessions. An unnamed session has an empty
label, revision zero, and no record. Each view includes `workspace`,
`session_id`, `root_run_id`, `revision`, `label` and the original `record`.

`POST /v1/sessions/labels` accepts `workspace`, `session_id`, `request_id`,
`expected_revision` and `label`. Labels are at most 120 Unicode characters,
with no controls, line breaks or surrounding whitespace. Empty clears a label.
Only an existing top-level session in the exact workspace may be labelled.

The first run's existing journal owns the `session_label_changed` event.
The label revision is that event's sequence, not the latest unrelated run
event. Concurrent edits require rereading the label. An identical request ID
and body returns the original event even after restart or a newer edit; reuse
with different content conflicts. Original JSON and unknown fields remain
available through normal run events and label snapshots.

Labels are operator metadata. They do not become model messages, alter
permission grants, rename workspace files or change fork ancestry.
Existing `request.fork` source run/event references describe the conversation
tree. Biv derives its tree/search from retained run metadata and these labels.
The exact reads are GET `/v1/runs` and this label read; [session export](session-export.md)
lists the fields, and its `runtime.session-export.v1` route exports one session.
Forking still requires a new run with an exact committed source event; it
does not restore files.

Biv exposes `sessions labels` and `sessions label` headlessly. Its `/session`
panel searches labels, IDs, model names and retained prompts; matching branches
keep their ancestors visible. `/back` restores a previous reading location in
the current client. Drafts remain scoped to their original sessions and grants
are unarmed on a session switch.
