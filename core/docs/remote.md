# Explicit remote core connections

Biv Core owns the SSH process. Biv continues to use the same v1 HTTP/JSON
Unix socket interface and executes no SSH command or runtime lifecycle action.
The remote machine must already run Biv Core with its own workspace,
credentials and provider configuration. Only GPT/OpenAI and Claude/Anthropic
are supported; connecting a machine adds no model provider.

```sh
biv-core remote connect \
  --host operator@build-host.example \
  --remote-socket '/absolute/remote/biv-core/core.sock'
```

This foreground command emits a `connecting` record containing a new private
`local_socket`. It emits `connected` only after that socket returns a
Biv Core v1 health response, including the remote core PID. Keep the command
running and use the emitted path:

```sh
biv --core-socket /path/from/local_socket --workspace /remote/project
biv --core-socket /path/from/local_socket plan \
  --workspace /remote/project --provider openai --auth oauth \
  --model EXPLICIT_MODEL --prompt 'Inspect this project'
```

The TUI's global `--workspace` is an absolute path on the selected core.
It is not required to exist on the client. It disables local Git inspection
and local-home abbreviation; drafts, sessions, tools, editors, graphs and
resource observation use that explicit core-side path. Headless commands keep
their own workspace flags. Without an explicit path, their existing local
current-directory defaults still apply.

The connection uses system OpenSSH with no user/system SSH config (`-F none`),
no remote command (`-N`), no PTY, agent forwarding or X11 forwarding. Supply
an actual host/IP, not a config alias. Optional flags:

- `--port N`, default 22.
- `--identity /absolute/key`, interpreted by OpenSSH, not read by Biv Core.
  With this option, OpenSSH uses `IdentitiesOnly=yes`.
- `--known-hosts /absolute/file`, an already-trusted host-key file.
- `--socket-dir /absolute/private/directory`, default
  `DATA_DIR/remotes`. It must be a real directory with mode 0700. Each connection
  creates its own directory and socket; an existing socket is never unlinked
  to make room.

Host checking is strict and authentication is noninteractive (`BatchMode`).
Unknown or changed keys fail rather than being enrolled automatically.
The selected SSH server must permit local Unix socket forwarding. OpenSSH
also applies local forwarding channel permissions: disabling local TCP
forwarding can deny Unix socket channels even when
`AllowStreamLocalForwarding local` is set. Biv Core changes no server policy.
The product creates no TCP listener.

Only local listener startup is retried within a bounded readiness period.
Once a forwarded request reaches a response or tunnel error, failure is
returned immediately. A listening socket alone is not proof of a reachable
remote core (`ExitOnForwardFailure` cannot guarantee the final destination).
There is no auto-start, deployment, automatic reconnection, account fallback or
replay of submissions.

Ctrl+C closes this connection, reaps its SSH process and removes only its own
temporary socket/directory. It does not cancel remote runs or stop the remote
core. Reconnect explicitly and resume with the original run ID/event cursor.
Unexpected SSH exit is an error, never a successful run outcome. Remote run
cancellation remains the explicit Biv/core API operation.

Protocol references: OpenSSH `ssh(1)` (`-L local_socket:remote_socket`, `-F`,
`-N`), `ssh_config(5)` (`ExitOnForwardFailure`, `StreamLocalBindMask`,
`StreamLocalBindUnlink`, `StrictHostKeyChecking`) and
`session.c:do_authenticated` / `channels.c:channel_connect_to_path`.
