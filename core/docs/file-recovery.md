# Appending and restoring retained files

`runtime.safe-file-edit.v1` adds `append_file`:

```json
{"path":"docs/notes.md","content":"\nA new note.\n","expected_sha256":"<observed raw file SHA-256>","restore_baseline":false}
```

Supply only the new text. The engine reads and preserves the existing bytes;
it does not ask the model to repeat them or add a newline automatically.
`expected_sha256` is the lowercase raw-byte digest returned by ranged
`read_file` or the current target observation below. A stale hash refuses the
write. The target must be an existing regular file for ordinary append.

With `restore_baseline:true`, the engine first chooses the complete retained
original from this goal's first admitted same-intent Work baseline. Failed
writers remain eligible as original sources. An ordinary run can restore only
its own baseline. The original bytes and the new suffix are written together
in one atomic replacement. Empty `content` performs exact byte restoration.
For a missing target, pass `expected_sha256:null`; an unexpected existing file
is refused. The parent directory must exist.

Both operations require the existing write grant and write scope, participate
in action approvals and effect accounting, and use the existing atomic writer.
The existing target and resulting file are bounded to 1 MiB. A nonempty suffix
and its base must be valid UTF-8 text without NUL; empty-suffix restoration can
restore any complete retained file bytes within the limit. Existing permissions
are preserved; an absent target uses the writer's normal file mode.

The target is checked after approval and again immediately before replacement.
Restoration also revalidates its fixed source before replacement. These are
optimistic checks, not filesystem isolation against external programs.
Legacy `write_file` and `edit_file` arguments remain valid.

Writable goal runs and runs with explicit evidence now record narrow file
start/finish receipts independently of command observation. Previously supported
targets that cannot be observed, such as contained symbolic links, retain the
writer's scope/stat/source checks and record `file_write_unobserved` instead of
inventing a preimage or an applied recovery fact. Outcome space is reserved
before effects; storage and cancellation failures still propagate. Existing
strictly observed ordinary and generated-image writes retain their behavior.
An observed preimage must come from the writer's opened root, not a later root
at the same pathname. Failed publication is not recorded as `not_applied` when
it created parent directories; that partial effect leaves an unknown outcome.

The result carries `path`, `before_sha256` (null for an absent target), `sha256`
and `bytes`. A restoration also carries its original `source_ref`.

## Reading the fixed original

`runtime.evidence-file-recovery.v1` adds
`read_evidence_file {path,offset_bytes?,limit_bytes?}`. Its fixed source is the
same baseline used for restoration; there is no arbitrary run-ID selector.
Source workspace, goal, intent, completeness, provenance, original size and
full byte hash must match. Quarantined or redacted sources are unavailable.
A missing or hash-only entry returns `content_not_retained`. Current contents
never stand in for missing historical bytes.

The result has:

- `path`, `size`, and `source_ref:{run_id,sequence,sha256,plan_sha256?}`;
- `offset_bytes`, `data_base64`, optional valid UTF-8 `text`,
  `next_offset_bytes`, and `eof`;
- separately observed `current_target:{exists,sha256?}`.

Offsets count original raw bytes, unlike decoded-text `read_file` offsets.
The default and maximum page is 64 KiB; a page may start inside a multibyte
character, in which case `text` is omitted and the exact base64 bytes remain.
The current target hash is available even when a prior replacement made that
target invalid text. It is a separate observation for the optimistic write,
not part of the immutable source or additional permission.

The existing [evidence limits and ceiling rules](evidence.md) still apply.
Restoration does not widen an old narrow baseline or authorize commands.
