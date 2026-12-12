# Safety and approvals

Ordinary work doesn't wait for you: edits, builds, tests, commits and installs
just run. Biv Core reads each action before it runs, and an action it recognizes
as risky waits once for your answer.

## When Biv asks first

- deleting a folder and everything in it (`rm -r`, `git clean`) when Git cannot
  bring it back, or deleting anything outside the project
- throwing away changes that were never committed, such as `git reset --hard`
- overwriting files outside the project, or changing their permissions
- changing a shell start-up file such as `~/.zshrc`, or scheduling a job to run
  by itself
- `git push`, publishing a package, an image or a release, and deploys
- sending data out: a request with a body, a pull request or issue change, mail
- reading secret files such as `~/.ssh` or `~/.aws/credentials`
- running a script downloaded straight into a shell

## What you can answer

Biv says in plain words, in the language of the conversation, what the action
would do, followed by `Enter Allow · Esc Cancel`. `Ctrl+O` shows the details.

- **Allow:** press `Enter`, then `Enter` again to confirm. An action that only
  sends something out is allowed with one `Enter`. Either way you allow that one
  action, not the next.
- **Cancel:** press `Esc`.

The work goes on either way. If what the action acts on changes after you allow
it, nothing runs and Biv says so. The keys on a waiting card are in
[The screen](tui.md#keys).

A request started from the command line with `biv -p` has no one to answer, so
it never waits: a risky action is refused, Biv hears that it needs you, and the
rest of the work goes on ([CLI contract](cli.md#one-off-requests-biv--p)).

## What the checks cover

| | What it covers |
|---|---|
| **Always refused** | deleting `/`, your home folder, a folder directly inside it or a top-level system folder such as `/usr` with everything in it; erasing a disk; `sudo`, `su` and `doas`; force push; shutting down; deleting keychain items or printing a keychain password; Biv Core's own credentials |
| **Asked once** | the risky actions above, recognized from the command and the paths it names |
| **Run and recorded** | reaching the network, installing software, a new file outside the project, a process left running, a script it cannot see into |
| **Not seen** | what a script, a `make` or `npm run` target, or an inline program such as `python -c` does inside |

These checks read only the shape of an action. They catch a model's mistakes
but are not a security boundary, and there is no operating-system sandbox. The
full rules are in Biv Core's [action approvals](../core/docs/action-approvals.md).
