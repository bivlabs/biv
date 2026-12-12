# Resource scheduling

`Engine.ModelScheduling(workspace)` adds a `resources` object to the existing
model scheduler snapshot. The existing `GET /v1/scheduler` handler and its
workspace/operator authorization apply unchanged. Each entry is an
`admission.Snapshot`; keys are `processes`, `lsp`, and `browser`.

```json
{
  "resources": {
    "processes": {
      "observed_at": "2026-11-09T00:00:00Z",
      "limits": {
        "total": 64,
        "per_workspace": 16,
        "queue_total": 64,
        "queue_per_workspace": 16
      },
      "active": [],
      "waiting": [],
      "recent": []
    }
  }
}
```

The example shows one resource only. LSP limits are 8/2/64/16 and browser limits
are 2/1/64/16 in the same order. These are host safety caps, not provider quotas
or measured throughput promises. Clients must tolerate absent resource fields
when connected to an older runtime.

An entry identifies its workspace, run and request when available, its local
slot ID, queue time, grant time and current wait reason. Reasons are
`global_limit`, `workspace_limit`, and `profile_busy`. All entries and recent
events are filtered to the exact requested workspace. An operator's empty
workspace filter can observe every workspace. Limits describe configuration,
not hidden workspace occupancy.

`recent` retains at most 256 `queued`, `acquired`, `released`, or `cancelled`
events per pool in this process lifetime. Each event contains its entry, local
sequence, timestamp and admission wait duration. It is a bounded diagnostic
window, not a durable audit log. Command arguments, URLs, credentials and internal
profile exclusion keys are omitted. Snapshots do not dispatch work.

Workspace queues rotate fairly. Within a workspace, at most three interactive
grants may bypass eligible background work before background work gets a turn.
Busy named browser profiles exclude only matching profile owners; separate
fresh profiles may progress within the caps. The filesystem profile lock still
excludes administrator or other-manager use.

Capacity ownership differs from durable acceptance:

- A queued process or LSP start has no accepted session. Matching request retries
  share its creation; conflicting request bodies fail. Cancelling its creator
  cancels queued creation. Cancelling a duplicate observer only ends that wait.
- After acceptance, process and LSP lifetimes belong to their manager. A caller
  disconnect does not terminate them. Explicit cancellation, shutdown, execution
  or initialization deadlines still apply.
- Browser reads and offline observations remain bounded request operations.
  Cancellation ends their owned process group and closes private CDP pipes.
  Capacity returns after group, descriptor, temporary-directory and profile-lock
  cleanup, including failure paths.

No running resource is evicted. A full pending queue returns a resource limit
error; it does not create a process receipt or silently retry. Restart does not
replay unknown process effects. Existing accepted process journals, input
receipts, LSP session snapshots and model-call fields retain their meanings.
