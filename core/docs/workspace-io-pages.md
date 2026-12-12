# Workspace file pages

`runtime.workspace-io-pages.v1` extends the workspace read tools. Without page arguments, a short successful read, listing or search keeps its text format. A truncated listing or search ends with a cursor hint. Retry with the original arguments and that `cursor` to receive JSON. No additional grant or endpoint is involved.

| Tool | Required | Optional page arguments | JSON result |
|---|---|---|---|
| `read_file` | `path` | `offset_bytes` (default 0), `limit_bytes` (4–1,048,576; default 65,536), `source_sha256` (64 lowercase hex digits) | `{path,source_sha256,encoding,offset_bytes,end_bytes,total_bytes,text,eof}` |
| `list_files` | `path` | `limit` (1–1,000), `cursor` | `{entries:[{name,kind}],next_cursor}` |
| `search` | `path,pattern` | `limit` (1–100), `cursor` | `{matches:[{path,line,match_offset_bytes,source_sha256,preview,preview_truncated}],skipped:{counts,examples:[{path,reason}]},next_cursor}` |

Any page argument selects the structured result. A read range cannot include `pages` or `images`. Document and picture reads keep their usual format-specific options. Ranges and search use only plain text: UTF-8, BOM-marked UTF-16, and CP949 that decodes cleanly to Korean. An encoding notice added by a whole-file read is not file content and is never searched. The raw file limit is 64 MiB and a page response is at most 1 MiB, including JSON escaping.

With `runtime.unified-work.v1`, a model's ranged read result also carries
`result_sequence`, assigned atomically with that committed tool-result event.
Use it as an observation's reading basis; it is a receipt identity, not a file
offset or permission. Whole-file plain text keeps its existing bytes.

For example, search with `{"path":"build.log","pattern":"FAIL","limit":1}`. Read a match with its `path`, `match_offset_bytes` as `offset_bytes`, and `source_sha256`. Offsets are zero-based bytes in the **decoded UTF-8 text** (BOM removed, original newlines preserved); the hash covers the **original file bytes**. Read again with the returned `end_bytes` and hash until `eof:true`. An offset at EOF returns empty text; past EOF, negative values and positions inside a UTF-8 character fail with `invalid_range`. `stale_source` means the original bytes changed: restart instead of joining the pages.

Listings are sorted by name in page mode; kinds are `file`, `directory`, `symlink` and `other`. Search follows the usual Git/ignore and non-Git traversal rules. Its Go regexp is applied to each whole logical line, not its 4,096-byte preview. A line is returned once, numbered from 1; its offset locates the first match even on a very long line.

Keep `path` and `pattern` unchanged on continuation; `limit` may change. `next_cursor:null` ends traversal. A page may have no matches and still have a cursor: a call scans at most 256 candidates and 64 MiB of source bytes. Accumulate skip counts across pages. A named unsupported file fails; in a directory, reasons are counted (`unsupported_type`, `unsupported_encoding`, `source_too_large`, `not_regular`) with up to eight examples per page. I/O errors and cancellation are not successful misses. Only a finished search without skips establishes absence within its search scope.

Cursors bind the workspace root, tool, arguments and ordered candidate names/kinds; resuming inside a file also checks its original digest. `stale_cursor` means restart the query. This is not a frozen tree: a file not yet inspected is read in its then-current state. A cursor conveys no path authority. An inventory exceeding 65,536 entries or 4 MiB of path metadata fails with `scope_too_large`; select a subdirectory. Non-UTF-8 entry names are refused instead of merging distinct names into replacement characters.
