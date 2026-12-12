# Auth control API

The service explicitly opens its own selected directory. HTTP authorization,
login transactions and run/goal lifetime ownership remain callers' work.

```go
type Config struct {
    Directory string
    Vault Vault
    Backends map[provider.Name]provider.Backend
}
func CreateEnvelope(context.Context, Config) error
func OpenSQL(context.Context, *sqlite.DB, Config) (*Manager, error)
func (*Manager) Close() error
func (*Manager) Status(context.Context, provider.Name, provider.AuthMode) (Snapshot, error)
func (*Manager) Inspect(context.Context, provider.Name, provider.AuthMode) (Snapshot, error)
func (*Manager) Change(context.Context, ChangeInput) (Receipt, error)
func (*Manager) LookupChange(context.Context, string) (Receipt, bool, error)
func (*Manager) Acquire(context.Context, provider.Name, provider.AuthMode, string) (Snapshot, func(), error)
func (*Manager) Availability(provider.Name, provider.AuthMode) string
```

`Snapshot` contains `Provider`, `Mode`, `Configured`, `BindingID`, `Revision`
(uint64), `AuthState` (string), optional `ExpiresAt` and `LastVerifiedAt`
(*time.Time), and `ActiveUses` (int). States are `not_configured`,
`unverified`, `refresh_verified`, `reauth_required`, and `recovery_required`. `Availability` reads only
the committed snapshot and the vault's presence, without the route lock, a
vault load or a refresh; it answers `""` (usable, also with an expired token
that can still be refreshed), `not_signed_in`, `reauth_required` or
`recovery_required`.
Presence, a successful load and an operator-supplied credential do not prove
provider acceptance. Only a successful refresh supplies a verification time;
it proves token endpoint acceptance, not model access or billing.

`ChangeInput` contains `RequestID`, `Provider`, `Mode`, `ExpectedRevision`,
`Operation` (`Set` / `Delete`, string constants `"set"` / `"delete"`), and
`Credential` (secret, set only). `Receipt` contains `RequestID`, `Operation`,
`Snapshot`, and `ProviderRevocation` (`"not_performed"`). Receipts represent
committed local effects, never provider revocation. Retry the identical input
to receive the identical receipt, including after restart and later changes.
Changing any semantic input for that request ID returns `ErrRequestConflict`.
Request IDs are 1-128 ASCII letters, digits, hyphens or underscores.
Trusted management recovery can use LookupChange without supplying a secret.
A committed request returns `(receipt, true, nil)`, an unknown request returns
`(Receipt{}, false, nil)`, and a prepared but uncommitted request returns
`(Receipt{}, false, ErrRecoveryRequired)`. It never repeats a vault mutation or
an OAuth code exchange.

Revision zero means no prior management binding. Explicit set/delete advances
the revision, even when deleting an already absent binding. Set allocates a new
opaque binding ID; delete clears it. Refresh preserves both binding and revision.
`ErrRevisionConflict` and `ErrBindingMismatch` are errors.Is-compatible.
`*InUseError` has `Count int` and unwraps to `ErrInUse`; it rejects any change
while leases exist. Acquire with an empty expected binding selects the current
binding; otherwise it must match exactly. Its release is idempotent. Admission
must store the returned public binding ID and release only at the end of the
whole run/goal lifetime. Acquire does not load a secret or call a provider.

`Get` and `Refresh` attach a nonserialized `Credential.BindingID`. A rejected
credential must keep this field through retry. `Refresh` with an empty previous
credential remains an explicit refresh. A nonempty, uncorrelated rejected
credential is accepted only by volatile `New`, before any explicit management
change, for existing embeddings. Persistent callers must use a credential
returned by this manager. Known account IDs cannot change during refresh;
unknown-to-known transitions also require explicit replacement. Refresh callers
share one bounded runtime-owned attempt per binding. Observer cancellation does
not cancel that attempt; Close cancels it and waits for workers to end.

`New(Vault, backends)` retains the volatile embedding constructor. Existing
Save/Delete delegate to the same lease-safe management mutation path, assigning
an internal request ID and using the current revision. Production management
must call Change to get durable retry identity and explicit CAS.

`OpenSQL` borrows the active database and locks the private signing envelope.
It reads metadata and `Vault.Configured` only, never Load or Keychain. During
first-run initialization, preexisting configured routes receive a random binding,
revision 1 and unverified state solely from presence. Existing metadata is
authoritative: a presence mismatch quarantines that route. No route, provider,
account or authentication-mode fallback is allowed.
Status reports current file presence even in recovery; its binding and revision
remain the last committed values and do not identify an ambiguous new record.

Inspect is the read-only observation API for diagnostics. It reads only vault
presence metadata and copies public state under the existing route and manager
locks. It never initializes a route, assigns a binding or revision, loads a
secret, calls a provider, or persists state. Presence drift, a pending mutation,
or a global store failure yields `recovery_required` only in the returned
snapshot, preserving recorded identity and verification timestamps. Presence
lookup failures return the sanitized `ErrRecoveryRequired`. A lazy route in a
volatile New manager has no binding or revision; present credentials are
`unverified`, and absent credentials are `not_configured`. Status retains its
existing initialization and durable quarantine behavior. Diagnostics does not
inspect the Anthropic OAuth route: the Claude subscription runs through Claude
Code, which reports it.

Metadata is a bounded private canonical snapshot, protected by a lifetime
nonblocking process lock. Each vault mutation has a durable prepare before the
vault call and a committed snapshot afterward. A prepare without a proven
commit returns `ErrRecoveryRequired`, retains its request fingerprint, and
quarantines that route across restart; it never retries the vault mutation or
claims success from presence. Refresh writes use the same prepare boundary.
Network refresh and the vault are not one transaction: a crash after provider
rotation but before local preparation may lose the rotated token. No provider
exchange is replayed by persistence recovery.

Metadata changes commit in SQL transactions. Only fresh profiles create the
private signing envelope; a missing envelope is never regenerated at SQL boot.
Malformed committed metadata is preserved and `OpenSQL` fails closed;
no partial record is accepted. Private files reject symlinks, nonregular files,
multiple hardlinks, wrong owners and nonprivate permissions. The directory is
an explicit absolute child whose parent already exists. Metadata is capped at
4 MiB and 4096 management request receipts; exhaustion rejects new management
changes rather than evicting retry evidence. Recovery is deliberately manual:
there is no automatic repair/rebinding API in this unit. Same-OS-user access
is the trust boundary. Direct vault writes outside this owner are unsupported.
