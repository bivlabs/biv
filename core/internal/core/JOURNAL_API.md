# Indexed journal contract

T07 preserves the JSONL wire/storage format, original event JSON, sequence
ordering, request receipts and per-event fsync. This contract separates resident
state from original payload reads. All run/process journals use one storage mode.

## Record storage

`internal/store/recordlog` imports only the standard library, never parent core.
The typed wrapper owns the file and its mutex.

```go
var ErrRange error

func Open(file *os.File, visit func(sequence uint64, raw []byte) error) (*Log, error)
func (*Log) Count() uint64
func (*Log) Append(raw []byte) error
func (*Log) Read(sequence uint64) ([]byte, error)
func (*Log) Scan(after, through uint64, visit func(sequence uint64, raw []byte) error) error
func (*Log) Batch(after, through uint64, maxRecords, maxBytes int) ([][]byte, error)
```

The file is already open O_RDWR; its caller closes it, including after Open
fails. Log owns only the index and borrows the descriptor. Calls require the
wrapper's lock, except initial Open before publication. Readers use ReadAt or
SectionReader and never move the append offset.

Open reads complete newline-delimited records sequentially. The visitor validates
the typed event and exact sequence while constructing its projections. Raw bytes
exclude the delimiter and are borrowed only during the callback. Log keeps one
end offset per committed record, not its payload. A final unterminated tail is
truncated as before; a committed parse/sequence error fails Open. No new record
size cap, Scanner default limit, checkpoint skip or rewrite is introduced.

Append accepts one encoded JSON record without its delimiter. Write and Sync
must both succeed before its offset/count becomes visible. A failed append
poisons further appends on that Log without advancing its committed index;
already committed ranges remain readable. It does not repair or discard
ambiguous effects. Typed wrappers preserve their existing failure notification.

Read uses one-based sequence; Scan and Batch select the exclusive after and
inclusive through range. Invalid ranges return ErrRange. Batch requires positive
count/byte targets, returns at most maxRecords, and normally at most maxBytes
of raw payload. Its first record is returned whole even if larger than maxBytes.
No skipped, split or silently truncated record is allowed. Scan preserves order.
Neither Read nor Scan nor Batch retains decoded records after return.

## Core wrapper

The parent owns `journal.go`, engine/submit, fork/history, source_event and server
integration. A semantic-consumer implementation owns `journal_index*.go` and
the remaining core journal consumers.

```go
// journal fields owned by the parent:
// mu, run, changed, file *os.File, log *recordlog.Log,
// evidenceBytes int, index journalIndex

func (j *journal) state() (Run, <-chan struct{})
func (j *journal) eventLocked(sequence uint64) (Event, error)
func (j *journal) scanLocked(after, through uint64, visit func(Event) error) error
func (j *journal) snapshot(after uint64) (Run, []Event, <-chan struct{}, error)
func (j *journal) batch(after uint64) (Run, []Event, <-chan struct{}, error)
func (j *journal) append(Event) error
func (j *journal) appendLocked(Event) (Event, error)
func (j *journal) appendReservedLocked(Event, int) (Event, error)

// Owned by the semantic-consumer implementation:
type journalIndex struct { /* compact sequence/identity projections */ }
func (j *journal) indexEvent(Event)
```

Open invokes indexEvent for each validated committed event. Append invokes it
after fsync, under j.mu, before notifying observers. It never performs I/O.
Index predicates must exactly match the old consumers, including presence-only
payload checks and first/latest selection. A record can contribute to multiple
projections. Do not classify an entire event solely by Kind.

Index request IDs to sequences and reread original receipts for content checks.
Keep compact state projections when completion/status cannot perform I/O:
pending instruction identities/counts, terminal run/sequence, bounded task output
at its terminal cut, and adoption metadata. Do not retain full Event arrays,
review targets, native payloads or large receipt objects as an alternative cache.
Preserve admission/settlement under the same lock.

appendLocked/appendReservedLocked return the exact freshly committed Event.
Receipt producers return it directly rather than adding a fallible read after
the effect has already been committed. The ordinary append API remains error-only.

Status callers must use state rather than snapshot(0). Reads that need an
original event must propagate I/O/decode errors; an unreadable receipt is not a
missing receipt, an unreadable history is not empty history, and an unreadable
result must not complete a task. Existing public error boundaries remain.

## Public core and process helpers

```go
func (e *Engine) Status(id RunID) (Run, <-chan struct{}, error)
func (e *Engine) Event(id RunID, sequence uint64) (Run, Event, error)
func (e *Engine) EventBatch(id RunID, after uint64) (Run, []Event, <-chan struct{}, error)
// Existing full-suffix Snapshot signature and meaning are unchanged.

func (m *processes.Manager) Status(id string) (processes.Record, <-chan struct{}, error)
func (m *processes.Manager) EventBatch(id string, after uint64) (processes.View, <-chan struct{}, error)
```

Batch uses 128 records and a 1 MiB raw-payload target. The typed record wrapper
pins the committed head and state/channel under its lock. Full Snapshot reads
the entire suffix through that fixed head. Core Snapshot keeps its existing
empty-suffix behavior for after > head; process Snapshot keeps ErrInvalid.
Single-event reads reject zero/out-of-range sequence.

Process integration also owns exact start/input/resize/secret request indexes,
byte counters and a bounded PTY prompt projection: accumulated SHA-256, last
4096 bytes and last PTY output sequence. Secret values never enter projections.
Existing attempted/queued-without-outcome receipts prohibit effect replay.
Live dropped-byte observations remain immediate in Status, List and Snapshot;
the pending dropped count enters an original state receipt only after its fsync.

## History and transport

History selection carries a journal pointer and immutable inclusive through
sequence instead of eagerly copying every run's events. Replay scans only the
selected ancestry, preserving checkpoint hash verification, native blocks,
message order, pending instructions and exact interrupted-result wording.
All existing fork route, session-index, depth, cycle and cutoff rules remain.

Server status and authorization use Status. NDJSON uses EventBatch and drains
while cursor < returned head, including terminal runs. It waits for changed only
when caught up and still running. Initial read failures use existing HTTP errors;
after streaming begins, a read failure ends the connection as before.

The scope excludes goalJournal/followQueue storage rewrites, fsync relaxation,
record deletion, dependency additions and installed-runtime changes. Metadata
remains O(record/request count); startup validation and complete history replay
remain O(total bytes). Explicit full Snapshot still allocates its full result.
