# Graph evidence plans

`runtime.graph-evidence-plan.v1` opts a goal into declared evidence. Its template keeps `evidence.paths` as the ceiling and sets `evidence.graph_plan`, for example `{"required_inputs":["pkg"],"artifact_paths":["pkg/.build"]}`. No version is sent inside `graph_plan`. `required_inputs` is required, even if empty. No implicit Git, ignore-file or build-directory rule applies. An absent plan keeps the legacy capture and limits.

Before reserving children, the engine takes the union of required inputs, the graph's `evidence_inputs`, and all its nodes' `write_scope` paths. It also includes the ceiling for exec, delegation, an unscoped writer, or an empty union. Roots are literal, sorted and deduplicated; out-of-ceiling paths and artifacts masking explicit dependencies or writes are refused. A graph may not redefine its goal's artifact paths. A declared directory input may contain a declared artifact subtree. The declaration does not change command arguments, grant access or sandbox a process.

When the runtime advertises `runtime.graph-evidence-ceiling.v1`, a new goal may set `graph_plan.anchor_ceiling:true` if both its template and goal grants already permit exec. Its first Work includes the entire ceiling before effects, even if the first writer cannot execute commands. For example, ceiling `["."]` and a writer scoped to `["docs/ideas.md"]` produce `[".","docs/ideas.md"]`; only the evidence is broader. A later exec repair copies this original scope and baseline. An omitted or false flag preserves the previous scope and hashes; existing anchors are never upgraded.

The first Work request stores the union in `evidence.paths`, the unchanged normalized `graph_plan`, and `template_sha256`. The latter is the lowercase SHA-256 of Go `json.Marshal` of the normalized template evidence, before adding this field. Each observation's `plan_sha256` binds the normalized effective evidence the same way. The engine's check of a Work uses this effective scope, not the original ceiling.

Complete source and artifact inventories are independently hashed, checked twice, and stored as immutable, path-sorted JSON Lines in the engine data directory. Regular files are hashed to EOF. A symlink entry records the target text, not target contents; escaping links and unsupported filesystem nodes fail observation. Directory mtimes are stability checks during a capture, not part of the state identity. Only the source inventory, canonical workspace and pinned plan determine the source state hash. A changed artifact is still audited, but is not a changed source.

Each pass permits 64 MiB of source bytes and 4 GiB of artifact bytes, with a separate 64 MiB inventory bookkeeping budget. The journal displays at most 256 entries, retaining at most 1 MiB per file and 4 MiB combined. A `hash_only` file has a verified full hash; `text_unavailable` on a change means the text diff is unavailable, not that the change was unverified. A failed inventory cannot produce a complete state hash.

`manifest` (source) and `artifacts` (when declared) each carry `sha256` and `count`. The model tool `read_evidence_manifest {source,sequence,sha256,offset?,limit?}` returns `run_id`, `sequence`, `manifest`, `offset`, metadata `entries`, `next_offset` and `eof`. The default and maximum page is 256 entries. `source:"current"` reads only this run; `"selected"` reads only its fixed `SourceRunID`/`SourceSequence` in the same workspace. Quarantined and redacted sources are unavailable. Pages authenticate the complete stored object, do not reopen the workspace, and do not reconstruct historical file contents from current files. No additional HTTP route is needed.

At graph admission, required inputs, graph inputs and intended writes get the first share of the bounded content and detail budgets. Explicit files are considered before their directory trees, and unrelated ceiling entries come last. These preferences neither add inventory entries nor remove them.

Non-graph Work submissions bind the full declared ceiling. Clients cannot
supply `template_sha256` on an external submission or goal template. The first
admitted planned Work, in the goal journal's admission order, anchors one
effective scope and immutable pre-effect baseline for that pinned intent.
Every later Work reuses both, including after a failed, cancelled or interrupted
writer. Narrower graphs remain covered; added dependencies or outputs outside
the anchor are rejected before effects and require a new pinned plan. An anchor
without a complete committed baseline cannot be replaced by a guessed current
snapshot. Earlier effects cannot disappear when final review selects a later
completed Work.

A copied `workspace_baseline` event carries
`workspace_origin:{run_id,sequence}` naming the original committed baseline.
It is a direct reference, including for siblings in the same graph; the
original event omits it. Clients validate that same-goal source's exact scope,
state hash, plan hash and manifests and its original graph union, then check
that the current graph's requested union is covered. A completed-only task
list is not sufficient provenance for an earlier failed writer.

An undeclared generated file stays a source. Hash-only storage lets the
inventory and review represent it within the streaming bounds, but a real
source change during a check still invalidates that check. The engine does
not promise to classify every repository automatically or silently repin an
insufficient plan.
