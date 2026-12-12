# Biv native-work evaluation inputs

These are synthetic tasks, not product code or new product dependencies.
Only each case's `seed/` files are copied into the model's workspace.
`oracle_test.go.txt` belongs to the external grader and is never supplied to
the model. The grader tests a copy of the result, preserving the original
workspace and its review receipt.

Use the same case files, model route, reasoning settings and limits before
and after the native-work changes. Record input hashes and actual outcomes.
A failed case stays failed; do not weaken an oracle or rerun it until it passes.

The seed modules intentionally contain a defect or a missing requested behavior.
Protected seed files must keep their original bytes. The model may add tests
only at the path named in the request. Do not place real user data here.
