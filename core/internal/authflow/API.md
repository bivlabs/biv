# Runtime-owned OAuth transactions

```go
type Config struct {
    Directory string
    Access *access.Manager
    Backends map[provider.Name]provider.Backend
    Redirects map[provider.Name]string
}
func OpenSQL(context.Context, *sqlite.DB, Config) (*Manager, error)
func (*Manager) Start(context.Context, string, StartRequest) (Info, error)
func (*Manager) Info(context.Context, string) (Info, error)
func (*Manager) Cancel(context.Context, string) (Info, error)
func (*Manager) Events(context.Context, string, uint64) (Info, []Event, <-chan struct{}, error)
func (*Manager) Close() error
```

`Start` takes the sealed actual client ID separately. `StartRequest` contains
`RequestID`, `Provider`, `ExpectedAuthRevision` and optional `ClientID`, using
snake_case JSON names. A supplied client ID must match the actual ID.
The actual client ID and request ID identify a transaction forever, including
terminal states. Changed input conflicts; another active login for that provider
conflicts. Different providers may exchange independently.

`Info` contains `LoginID`, `Provider`, `State`, `ExpiresAt`, `Sequence`,
`AuthorizationURL` (only while awaiting authorization), `SanitizedError`,
and optional `Result` (`*access.Receipt`). `Event` contains `Sequence` and `Info`.
`State.Terminal()` identifies completed observations. Events use NDJSON over HTTP
and sequence cursors; the returned change channel closes on the next transition.
Cursors beyond the current sequence are invalid. Zero replays all events.

The runtime passes registered loopback redirects. There is no caller redirect
field. Fixtures may configure localhost port zero; the listener binds before
BeginOAuth receives the resulting actual redirect. Lifetimes are ten minutes.
Request context cancellation ends observation only. Cancel and Close cancel
network operations and close callback listeners. Backends must honor context.

The durable private store contains public transaction metadata and events only,
never provider.Login, state, verifier, authorization codes or tokens. Authorization
URLs are supplied from live memory only, including during event replay. `OpenSQL` borrows the active database and holds the private login directory
lock. Each transition and its receipt commit in one SQL transaction. Corrupt
committed data is preserved and rejected. Capacity is finite; receipts are not
evicted to make room.

Before exchange, the exchanging transition is committed. Access changes use
`login_<login_id>` with the initial expected revision. Cancellation serializes
with a local commit: a commit that already won is reported as completed.
On restart, incomplete transactions query
`Access.LookupChange(ctx, requestID) (access.Receipt, bool, error)`.
A matching proven receipt completes the transaction; otherwise it becomes
interrupted with `unconfirmed` or `recovery_required`. No exchange is retried,
and credential presence is never proof. Close records interrupted transactions.
Local cancellation does not revoke provider authorization.

HTTP integration adds `Server.Logins *authflow.Manager` and registers these
operator-only handlers: `startLogin`, `loginStatus`, `cancelLogin`, `loginEvents`.
Routes are POST `/v1/auth/logins`, GET/DELETE `/v1/auth/logins/{id}` and GET
`/v1/auth/logins/{id}/events?after=N`. POST acceptance is not login completion.

A POST body may set `open_browser` (`runtime.auth-login-browser.v1`). `Start`
then calls `Config.OpenURL` with the authorization URL and reports `browser`:
`opened` or `failed` in that response only. Without `Config.OpenURL` nothing is
opened and the result is `failed`. The first call that asks for a browser
claims the attempt for that login. `StartCurrent`, used by the connection
form, always asks. Only an `https` URL is opened, the flag is never stored,
and a failed open leaves the login awaiting authorization.

The callback answers the browser with `signin.html`, one self-contained page
with no scripts and no external requests. It shows only the current outcome:
`accepted`, `cancelled` or `failed` (200), `invalid` (400 or 409), or `unsaved`
(503). Only `access_denied` means cancelled. Other provider errors record
`authorization_error`, with a `:<code>` suffix only for a recognized OAuth
authorization error. Unknown codes and descriptions are not copied into receipts.
It uses the engine's active language, defaulting to English when unset.
The response includes Content-Length so it is complete before a finished login closes its
listener. The accepted page is sent before the code exchange finishes, so it
never reports success.
The lead owns route classification, registration, lifecycle, and feature flags.
