---
name: code-cleanup
description: "Pick when asked to clean up, tidy, simplify or refactor code that already works, or to remove dead or duplicate code, while what it does stays exactly the same. Not for behavior changes, new features or bug fixes: use code-craft, or bug-hunt to find why something breaks."
---

# Code cleanup

Use this to make working code smaller or clearer without changing what it does. Success is the same behavior with less or plainer code; the person should notice nothing except that later changes get easier.

## 1. Lock the behavior

- Name what must stay the same: outputs, saved data, messages other programs read, public names.
- Find the check that proves it: the project's tests, or a few checks written now against today's public behavior. Run it and see it pass before the first edit.
- If no check can be built, change only what reading every caller shows to be safe, and say so in the report.
- Keep to the scope: the files asked about, or the files of the change being tidied. Do not widen it on the way.

## 2. One change at a time, by risk

Sort every finding before touching anything:

- **Safe**: unused imports, unreachable code, commented-out leftovers, a duplicate that an existing helper already covers.
- **Careful**: renaming something local, pulling repeated lines into one function, merging two near copies.
- **Risky**: public names, routes, stored field names, config keys, error behavior, anything that runs in parallel. Leave these as they are and list them in the report.

Do the safe ones, then the careful ones, one kind at a time, and run the lock check after each.

Before deleting anything, search the whole project for every caller and find out why it is there, from its history when the reason is not plain. An empty error handler or an old compatibility layer may be on purpose.

Prefer deleting and reusing over adding a layer. Count lines removed, not lines moved: wrapping the same code in a new function is not simpler.

## 3. Close and report

- When a change breaks the check, undo exactly that change. After three failed tries on one file, leave the file as it was, mark it not done and carry on with the rest.
- Run the lock check once after the last edit and see it pass.
- Report in plain words: what got simpler, how the behavior was held the same, what was skipped and why, the risky items left alone and what was not checked. A skipped item is never described as passed.

## Pitfalls

- Editing or deleting a test to get the check passing. A test may go only when breaking the code shows it can never fail, and the report then names it.
- Several kinds of change in one step, so a failure cannot be traced to one of them.
- Fixing a bug found on the way. Leave it as it is and report it as its own note.
- A new library or framework brought in under the name of tidying.
- Trusting a saved snapshot of the output as the only proof that behavior stayed the same.
