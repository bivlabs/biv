# Security

## Reporting a vulnerability

Please report security problems privately: open this repository's **Security** tab
and choose **Report a vulnerability**. Do not open a public issue for a security
problem. Problems in the runtime itself belong to
[Biv Core](https://github.com/bivlabs/biv/security). Describe what
you found, how to reproduce it, and the version or commit you used. There is no bug
bounty.

## Security model, in short

- Biv is a client. Biv Core makes every model call and runs every tool; Biv
  keeps no provider credentials. Subscription sign-ins happen in Biv Core and your
  browser; an API key piped to `biv auth set-key` is passed to Biv Core once and
  not kept.
- Biv connects only to the runtime it was registered with, using a private
  capability file, and checks the runtime executable's SHA-256 before starting it.
- It runs a local program only on your explicit action, for example the Claude Code
  sign-in the runtime reports (started without a shell) or opening a picture.
- It reads the clipboard only when you press Ctrl+V.
- Biv sends nothing to the Biv project: no usage tracking, no crash reporting and no
  Biv account. What you type, the notes Biv recalls and what it reads to do the work
  (files, command output, web pages, and pictures of the browser, the screen or an app
  it is using) go to the model provider you signed in to, under your account and its
  terms. Biv Core also reaches the web for the pages and searches the work needs and
  for the checked downloads of setup.
