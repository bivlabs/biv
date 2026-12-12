---
name: git-ops
description: "Pick for any git work: saving clean restore points, rebase and fixup, finding when or why something changed (log -S, blame, bisect), recovering lost work, and sending a repository somewhere only when the person asked. Not for putting a site online: use web-launch."
---

# Git ops

Use this whenever you run git beyond a quick status. Be exact and conservative: read the repository's state before deciding anything, and change history only when asked. The person never has to learn git words. Hashes, branch names and commands are your working material; what they hear is the outcome.

## Read the state first

Run these with run_command before acting:

```
git status --short
git branch --show-current
git log --oneline -20
git diff --stat
git diff --staged --stat
git rev-parse --abbrev-ref @{upstream}
```

A missing upstream or a missing main branch is normal; note it and pick the nearest real base. A failed lookup proves nothing. Then decide which job this is: commit, rewrite history, answer a history question, recover, or just report state. Rebasing, resetting and deleting branches happen only when the request or the project's workflow calls for them.

## What only the person's request allows

- Sending anything off the Mac (a push, publishing a repository, creating a hosted copy) happens only when the person asked for it. Saving commits locally needs no request.
- Rewriting history that was already pushed or shared is refused unless the person asked for exactly that rewrite. Say plainly why you stopped.

## Committing

- Read the last 20 subjects and copy the project's style (Conventional Commits, prefixes, tense, language).
- One commit, one reason to change. Split unrelated edits with `git add -p` or by path. Keep a refactor apart from a behavior change.
- Each commit should build and pass tests on its own when practical.
- Subject under about 72 characters, imperative, says what changes. Body explains why when it isn't obvious.
- Never stage secrets, environment files, build output, editor files or large binaries. Check `git diff --staged` first.
- Don't add co-author trailers unless the project asks for them.

## Rewriting history

- Only on commits that never left this Mac, unless the person asked for exactly that rewrite.
- Before any rebase, note the current tip: `git rev-parse HEAD`. That hash is your way back.
- Fold small corrections with `git commit --fixup=<sha>` then `git rebase -i --autosquash <base>`. Use `GIT_SEQUENCE_EDITOR=:` to accept the planned todo without an editor.
- On conflict, resolve the file, run tests, `git add`, `git rebase --continue`. If it goes wrong, `git rebase --abort`. Three failed resolutions mean a new route, not a fourth try.
- When the person asked to send a rewritten branch, push with `--force-with-lease`, never plain `--force`.

## Answering history questions

- When was this string added or removed: `git log -S'text' --oneline -- path` (or `-G'regex'`).
- Who last touched these lines and in which commit: `git blame -L start,end path`, then `git show <sha>` for the why.
- How a function evolved: `git log -L :name:path`. Which commit broke it: `git bisect start <bad> <good>`, `git bisect run <test command>`, then `git bisect reset`.
- Prove the answer with the diff line, then tell it in plain words ("this changed on Tuesday, when the sign-up form was added").

## Recovering

- Lost commits after a reset or bad rebase: `git reflog`, find the hash, `git branch rescue <sha>`. Dropped stash: `git fsck --lost-found` lists dangling commits to inspect.
- Before any destructive step, make a backup branch. It costs nothing.

## Report

Tell the outcome in plain words ("saved a restore point", "went back to this morning's version"), only after `git status` and `git log -1`, run after your last step, show it. Then say what you did not check, such as tests on the new commit.

## Pitfalls

- `git add -A` sweeping in unrelated files.
- Pushing because a remote exists when the person never asked to send anything.
- `git checkout -- .` or `reset --hard` on uncommitted work you didn't make.
- Interactive commands that wait for an editor and hang a background process.
