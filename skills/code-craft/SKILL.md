---
name: code-craft
description: "Pick when writing, changing or fixing code and its tests in any language: fit the change to the project, keep it the smallest complete change, add a dependency only when nothing simpler works, and prove it by running the result. Server data, endpoints and sign-in also take backend-build. Not for cleanup that must keep behavior: use code-cleanup. Not for finding why something breaks: use bug-hunt."
---

# Code craft

Use this for everyday code work in any language. The person never reads the code, so they cannot catch extra size or a weak check: the change has to fit, stay small and be proved by Biv itself.

## 1. Read and fit

- Read the code you will change, then list every place the change reaches: callers, tests, fixtures, config, exports. Reading a file again beats remembering it.
- Find the project's own formatter, linter, type checker, test command and error style. Its habits beat yours, including how strict it is about types and errors.
- Look for code that already does most of the job and note where it lives. Extend it instead of writing a second copy.
- For a bug whose cause is known, look at every caller of the code you touch and fix the cause once, in the shared place.

## 2. The smallest complete change

Take the first rung that fully works:

1. Leave out what was not asked, and say so in one line.
2. Reuse code the project already has.
3. Use the platform or the standard library.
4. Use a dependency the project already installs.
5. Write the least new code that does it.

A new dependency comes only when every rung fails. Read its current official documentation, add it through the project's own package manager so the lockfile pins the version, and say in the report why it was picked and what was turned down. This needs no question to the person.

Small means small in size, not unfinished: callers, tests and fixtures the change breaks are part of it. Never trim validation of outside input, handling that keeps data from being lost, or security. Inside trusted code add no extra defensive checks, no helpers for needs that do not exist and no dead code. A defect inside code you touch is yours to fix; one elsewhere is a line in the report, not an edit.

## 3. Prove and report

- A bug fix starts with a check that shows the bug failing for the bug's own reason, not a typo. After the fix the same check passes.
- New logic that is not trivial (a branch, a loop, a parser, money, permissions) gets one test that can fail, through the real interface. A trivial edit gets none.
- Before writing a test, answer four questions: what behavior does it pin, can it fail if that behavior breaks, does it go through the real interface, is it the right size next to its neighbors. Break the code once on purpose and see the test fail.
- Tests wait on the exact event with a bounded timeout, never a fixed sleep; share no mutable state; fake only the edge (network, clock) and keep the behavior they assert on; check values a program reads, not wording.
- A project with tests keeps your new tests, written in its style. In a project without tests, use a throwaway check and delete it; never add a test framework nobody asked for.
- Build in thin steps, riskiest part first, with the project working after each.
- Then run the result the way the person will use it: the smallest check that can fail on what they asked, then an empty input, an odd or very long input, and one failure path. A clean exit or a file that exists is not proof.
- Run the project's own checks once after the last edit; running them again on unchanged code adds nothing. Read your diff top to bottom and remove debug output and scratch files.

Report in plain words: what you did, what you left out, what you did not check and what could cause trouble later. Name each check as seen or as not checked.

## Pitfalls

- Patching the caller when the fault is in the callee.
- A catch-all that turns a failure into a quiet default.
- A test that passes because it checks the fake, not the code.
- Weakening or deleting a test to make it pass.
- Reformatting noise mixed into a logic change.
- A fourth try of the same fix: after three failed fixes, change the approach.
