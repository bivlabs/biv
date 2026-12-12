# Foreground command output

`runtime.command-output-ranges.v1` adds range reads to `run_command`. The
command still runs once, with its original argv, deadline and approval. Its
`output` and `truncated` describe the first 64 KiB, not the archive. Evidence
receipts retain the same preview and `output_state`. Live `command_output`
events are sampled progress, not an archive.

The tool result adds `output_ref: {sequence, sha256, total_bytes}` and
`capture_state`. The sequence identifies the finalization event in the run
journal. The digest and byte count cover the **observed combined byte
stream**, including omitted bytes. A nonzero exit can have `complete` output.
Cancellation, timeout, signal termination or a pipe closed before EOF makes
the capture `partial` even when every observed byte was saved. An unknown
suffix is not counted or represented as a known-size gap. If persistence
fails there is no usable ref; the error accompanies the real command result.

Each command can retain up to 8 MiB raw, within 32 MiB raw per run. Near its
limit the capture keeps a head and reserves up to 64 KiB for a rolling tail.
Earlier finalized outputs are immutable. Once the run has no space left,
a later nonempty command has a `partial` ref with a gap covering all observed
bytes; it is not stopped or rerun. Base64 and journal metadata are additional
disk overhead, not charged as raw bytes.

If retention has no tail capacity, a truncated tool preview keeps a bounded
head and the final 4 KiB within its existing 64 KiB raw limit. A visible marker
names the original omitted span, total bytes and tail span. Its
`capture_state` remains partial or unavailable; the preview does not fill the
archive's gaps. Evidence receipts keep their original first-64-KiB bytes.
This fallback prevents a late error from disappearing when a run exhausts
its archive budget, without rerunning the command.

Call `read_command_output` with `source` (`current` or `selected`),
`sequence`, `sha256`, and optional `offset_bytes` (default 0) and `limit_bytes`
(1–65536, default 65536). The selected source must be in the same workspace
and the finalization must lie within its selected sequence prefix. There is
no path or arbitrary run-ID input. Quarantined runs are unavailable; range
reads fail closed for journals with redactions. A legacy event, orphan chunk
or absent finalization yields `output_not_retained`.

The result includes `run_id`, `output_ref`, `total_bytes`, `capture_state`,
`offset_bytes`, `next_offset_bytes`, `data_base64` and `eof`. `text` is
present only for a valid UTF-8 slice. Spans have half-open coordinates
`{start_bytes, end_bytes}`: `retained_spans` and `omitted_spans` describe the
known stream. A read stops before a gap. A read starting inside the gap
returns `gap`, empty data and the offset after the gap. `eof` means the end
of observed bytes, not proof the capture was complete.

Journal events `command_output_chunk` and `command_output_finalized` travel
on the existing authorized event stream. They are not model messages. The
reader is separate from `read_run_event` and its recall allowance.

With `runtime.structured-tool-errors.v1`, a nonzero command's JSON result keeps
its complete `output_ref` and adds `tool_error` inside the object. The tool
message remains an error. No prose is appended after the closing brace.
Legacy text errors in stored journals remain unchanged.
