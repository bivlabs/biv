# Local capability authority

`control` is a Biv Core runtime package using only the Go standard library.
It establishes a protocol boundary between clients running as the same OS user,
not a sandbox against that user or proof of an authenticated human.

## Lifecycle and management

- `Initialize(dir string) error` explicitly initializes a private authority
  directory (its parent must exist). Repeating it validates the existing store.
- `Open(dir string) (*Store, error)` opens an initialized authority, with an
  exclusive nonblocking process lock. It never creates a root.
- `ReadOperatorToken(dir string) (string, error)` explicitly reads the operator
  capability for trusted local management. Never call this from ordinary client
  connection/preparation paths or return it in health/preparation responses.
- `(*Store).Close() error` invalidates every principal and observation signal.

The directory is private, with private regular single-link files. The directory
itself and its files cannot be symlinks; ancestor directories are trusted.
The root is random private key material, checksummed for accidental corruption.
Neither a missing root alongside any ledger nor a malformed root is replaced.

## Admission

`Authenticate(token string) (Principal, error)` accepts only issued capabilities.
`Principal` has unexported fields and cannot be constructed from caller JSON.
Its `Descriptor()` returns a copy of `Descriptor{ID, ClientName, Workspaces,
Grants, ExpiresAt, GoalID, Operator}`. Display fields do not grant authority.

`Valid()`, `IsOperator()`, `HasGrant(grant)`, `AllowsWorkspace(workspace)`,
`AllowsGoal(goalID)` and `Allows(workspace, goalID, grant)` recheck the live
authority. `Allows` requires all three restrictions. Operator principals are
unrestricted. Workspace matching is exact, canonical and absolute; registering
a parent never grants a child or sibling. Owner scope is the sole exception: a
registration whose workspaces are exactly `["/"]` matches every canonical
absolute workspace (`AllowsWorkspace` and `Allows` share this rule). Policy
principals are never owner-scoped, even when issued for `/`. Existing symlink aliases and relative,
unclean, duplicate scopes are rejected. Scopes need not exist yet. Callers must
use each resource's authoritative workspace/goal, not trust request fields.
An unrestricted ordinary principal accepts any goal inside its workspace.

`Done() <-chan struct{}` closes on revocation, expiry, release, store close or
storage failure. Stream handlers select on it. This notification does not cancel
work already admitted; the runtime retains ownership of work cancellation.

## Durable clients

`Register(operator Principal, input Registration) (Issued, error)` requires a
live operator from this store. `Registration` contains `RequestID`, `ClientName`,
`Workspaces []string`, `Grants []string`, and `ExpiresAt time.Time`. Expiry must
be in the future and no more than `MaxClientLifetime` (30 days) from issuance.
At least one exact workspace and grant is required; `/` must be the only
workspace when present. The wire and ledger shapes are unchanged. Grant and workspace order
are immaterial; duplicates are invalid. Client names `operator` and `admin`
(case insensitive) are reserved. IDs are assigned by the authority.

Delegable grants: `read`, `submit`, `control`, `write`, `exec`,
`memory.workspace.read`, `memory.workspace.write`, `memory.user.read`,
`memory.user.write`, `auth.read`, `billing.api-key` (permits explicitly
requested API-key execution inside the client's workspaces), and `manage`
(`ManageGrant`; only with workspaces exactly `["/"]`, for the server's
management routes). All other grants, including operator, are rejected.

`SetupClient(operator Principal, clientName string) (SetupResult, error)`
returns the client's live owner-scope pair, a task registration with the
ordinary grants except `billing.api-key` and a management registration with
`read`, `auth.read` and `manage`, while both have more than `SetupRenewal`
(7 days) left (`unchanged`). Otherwise it registers a new pair with a random
request ID and 30-day expiry (`renewed`, or `created` when none was live); the
old pair is not revoked. The ledger records ordinary register events.
`SetupResult` formatting redacts both tokens.

`Issued{Token, Client}` is the sole client token-delivery result. Its formatting
redacts the token; the explicit `Token` field is for private delivery only.
An identical canonical request under the same request ID returns exactly the
original capability after restart, even if expired or revoked; re-delivery never
reactivates it. A changed request conflicts. `Revoke(operator, clientID) error`
durably revokes a known ordinary client and is idempotent.

## Runtime policy children

`IssuePolicy(workspace, goalID string, ttl time.Duration) (Issued, func(), error)`
is a trusted runtime-only method, never an HTTP registration action. It issues
`read` and `memory.workspace.read` for exactly one workspace and nonempty goal,
for at most `MaxPolicyLifetime` (5 minutes). The returned idempotent release
function revokes it. Credentials and receipts exist only in memory and vanish
on expiry, release or close. Deliver tokens through a private inherited channel.

## Persistence and errors

Client tokens are domain-separated HMAC derivations under the random private
root, with a fresh random client ID as input. The ledger stores no bearer values.
Each canonical JSON event contains a sequence, previous-record MAC and root-keyed
MAC. A mandatory initialization record binds even an empty ledger to its root.
Complete newline-terminated records are committed and strictly validated,
including their semantic transitions. Only a non-newline-terminated final tail
may be truncated and synced during recovery. Complete malformed records are
never skipped. A write is acknowledged only after file sync; creation also
syncs the directory. Ambiguous write/sync failure poisons the live store.
Retrying after reopening resolves whether the record committed.

The append-only ledger is bounded to 64 MiB. The root and ledger must be backed
up together. This design detects corruption and mismatched roots; it does not
detect an OS user restoring an older complete root/ledger backup or truncating
an entire valid suffix. Filesystem power-loss guarantees depend on file and
directory fsync support. Same-user code that reads the private root can act as
operator; ordinary client code must never discover it automatically.

Ledger compatibility: validation is strict on replay. A build predating owner
scope replays an `["/"]` registration and treats it as the exact path `/`; it
fails `Open` with `ErrCorrupt` on any `billing.api-key` registration, because
the grant is unknown to it. A build predating `manage` likewise fails `Open` on
any `manage` registration. This build fails `Open` on a ledger record
combining `/` with another workspace, or `manage` with an exact scope, rather
than widening it.

Sentinel errors support `errors.Is`: `ErrInvalid`, `ErrUnauthorized`,
`ErrForbidden`, `ErrConflict`, `ErrExpired`, `ErrRevoked`, `ErrClosed`,
`ErrCorrupt`, `ErrLocked`. Errors and descriptors never contain token values.
