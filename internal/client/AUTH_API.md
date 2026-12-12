# Biv auth client contract

Types are defined in `internal/protocol/auth.go` (published with this contract).
All methods below are on `*client.Client`:

```go
AuthStatus(context.Context) ([]protocol.AuthEntry, error)
SaveAPIKey(ctx context.Context, provider, requestID string, revision uint64, key []byte) (protocol.AuthReceipt, error)
DeleteAuth(ctx context.Context, provider, mode string, input protocol.AuthDelete) (protocol.AuthReceipt, error)
AuthChange(ctx context.Context, requestID string) (protocol.AuthReceipt, error)
StartLogin(context.Context, protocol.LoginStart) (protocol.LoginInfo, error)
Login(ctx context.Context, id string) (protocol.LoginInfo, error)
CancelLogin(ctx context.Context, id string) (protocol.LoginInfo, error)
LoginEvents(ctx context.Context, id string, after uint64, consume func(protocol.LoginEvent) error) error
```

`AuthDelete.ExpectedAuthRevision` and `LoginStart.ExpectedAuthRevision` are
`uint64`, always serialized including zero. `AuthEntry.AffectedActiveWork` is
`*int` (nil is unknown). Receipt snapshots use `AuthSnapshot.ActiveUses int`.
`LoginInfo.State` is string; `LoginInfo.Terminal()` recognizes completed,
failed, cancelled, expired and interrupted.

Construct the separate management client with:

```go
client.NewManagementWithCapability(
    dial func(context.Context, string, string) (net.Conn, error),
    capability func(context.Context) (string, error),
) *client.Client
```

The constructor never loads authority. It restricts requests to auth and feature
negotiation routes, so it cannot submit tasks. Ordinary clients may call
AuthStatus, but all other auth methods require a management client. Every auth
action checks `runtime.auth.v1`; ordinary task operations never require it.
Do not replace the normal task client with the management client.

`SaveAPIKey` consumes and clears the caller's key on every return, clears its
encoded body, and never retries. Transport or response failure can mean an
unknown outcome: call `AuthChange` with the request ID, never resend the secret.
Login observation cancellation only detaches; `CancelLogin` is explicit.
`LoginEvents` returns on stream EOF; callers reconnect explicitly from their last
observed sequence. No browser, callback listener, refresh or provider work runs
in Biv.

`HTTPError` retains `Status int`, `Message string` and its existing `Error()`
wording, with new `Code string` and `AffectedActiveWork *int` fields.
