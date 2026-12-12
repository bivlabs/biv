# Security

## Reporting a vulnerability

Please report security problems privately: open this repository's **Security** tab
and choose **Report a vulnerability**. Do not open a public issue for a security
problem. Describe what you found, how to reproduce it, and the version or commit you
used. There is no bug bounty.

## Security model, in short

- Biv Core runs the tools a model asks for (files, commands, a browser) on your
  machine, within the grants you give each client. The blocked-command check is an
  accident guard, not a sandbox and not a security boundary.
- Clients reach the runtime through a private Unix socket in the data directory
  (mode 0700) with scoped capabilities. A process running as your user that can read
  that directory can act as the operator: this is a protocol boundary, not isolation
  from your own account.
- Provider credentials are stored AES-GCM encrypted in the data directory, with the
  vault key in its `master.key` file beside them. Biv Core keeps them out of its run
  records, replies and terminal output. When a provider refuses a request, its
  response is kept for 30 days for diagnosis, and key, token and e-mail shaped text
  in it is masked first.
- The Claude subscription runs through your own Claude Code, which keeps its own
  login. Biv Core never reads or stores that token.
