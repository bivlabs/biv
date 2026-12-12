---
name: quality-check
description: "Pick when your own change is finished and must be reviewed before you call it done, or when the person asks for a review of code: walk the request against the change and list only problems shown by a concrete failing case. Not for finding the cause of a known failure: use bug-hunt. Not for judging a screen: use page-check. Not for a pre-launch security pass: use security-audit."
---

# Quality check

Use this on your own finished change before you call it done, or when the person asks you to review code. You review alone: read the change as if someone else wrote it, and let each claim stand only on a check you ran. The result is a short list of real problems and a plain line on what was not checked.

## 1. Scope and run

- Name what is under review (the change, some files, a feature) and what is not.
- Read the tests that cover it first, then the change in full, then the code it calls and the code that calls it.
- Run the project's own checks that reach the change: tests, type checks, linters, and a dependency audit when it has dependencies. Keep the output in your scratch area.
- Tell old failures from new ones. When a check fails, run it on a clean copy of the project from before the change; only what fails after and not before counts against the change. List the old ones apart.
- A check that could not run makes the review partial. Name it and the reason; never count it as clean.

## 2. Walk the request against the change

- Take the person's request line by line. For each line: done, done differently, or missing. Then list what the change does that nobody asked for.
- Follow each changed path with an awkward input: empty, very long, the wrong kind, a missing file, no network, the same action twice.
- Look for input used without a check where it enters, errors swallowed, data that can be lost or overwritten, loops or queries with no bound, slow work where people wait.
- For each new test, break the code it guards once and see the test fail, then restore the code.
- A screen to judge or a launch to clear goes to page-check or security-audit; note it rather than judge it here.

## 3. Report

- Before you list a finding, try to refute it: run the failing input, look for the guard you may have missed. A finding you could not reproduce is dropped.
- Each finding names the concrete input or path that fails, where it is (file and line), the smallest fix, and what leaving it costs the person.
- Most harmful first, at most eight. Say how many smaller ones were left out.
- On your own change, fix each finding and run the checks again after the last edit. On a review the person asked for, the list is the result.
- End with what you checked and found clean, and what was not checked and why.

## Before you call it done

- Every line of the request is done or named as missing.
- Every finding left in the list was reproduced, and every fix was checked after the last edit.
- Old failures are listed apart from the change's own.
- The scratch files and processes you started are gone.

## Pitfalls

- Padding the list with style notes that bury the real problem.
- Counting a green run whose tests never reach the change.
- Charging an old failure to the change.
- Listing a problem nobody can reach.
- Committing or rewriting history as part of a review.
