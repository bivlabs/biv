# Model scheduling observations

`runtime.model-scheduling.v1` advertises model-operation scheduling in this
instance. `GET /v1/scheduler?workspace=/exact/path` requires ordinary `read`
authority for that workspace. Only an operator can omit the workspace and see
all flows. Goal-policy capabilities cannot enumerate workspace scheduling.

The response is an observation, with no provider request or dispatch side effect:

```json
{
  "observed_at": "2026-11-09T20:30:00Z",
  "limits": {"total": 8, "per_workspace": 2, "per_auth_route": 4},
  "active": [],
  "waiting": []
}
```

Each call has `slot_id`, `queued_at`, `workspace`, `provider`, `auth`,
`purpose`, optional `run_id` and `binding_id`. Waiting calls include a `reason`
and, when known, `retry_at`. Slot IDs are instance-local observation IDs, not
durable requests or authority to cancel work.

Reasons distinguish `global_limit`, `workspace_limit`, `auth_route_limit` and
`provider_backoff`. An expiry can occur between the observation and its next
dispatch; an absent reason is not a completion claim. Authentication routes are
the exact provider, auth mode and runtime-owned binding. A route cooldown does
not change the provider, account or billing route.

The host can set `core.Config.ModelConcurrency`; zero fields receive documented
defaults. Limits are application safety caps, not measured provider quotas.
They are not accepted from task payloads or caller role assertions. Waiting is
bounded to 256 calls globally and 64 in one workspace. Overflow fails the
affected run without a model attempt or model-call budget reservation.

The core reserves capacity around one generation, native compaction, token
count or model-inspection operation. Credential preparation precedes the
reservation; tools, child waits, refresh and retry delay do not hold it.
Standalone model inspection has an empty workspace flow and is visible only in
the operator's all-flow view. In-run inspection keeps its run's workspace and
auth binding.

A queued run receives durable `model_wait` events. Their `model_wait` payload
contains `state` (`waiting`, `admitted`, `cancelled`), `purpose`, initial
`reason`, optional `retry_at` and terminal queue `milliseconds`. An admitted
scheduler slot is distinct from a provider attempt. Existing `model_request`,
`model_metrics`, usage and goal-budget records keep their meanings. Generation
and compaction reserve the existing goal model-call budget after waiting;
token-count and metadata observations do not add new kinds of goal spending.

Cancellation before handoff removes the waiter; after handoff the caller keeps
capacity until its provider operation returns. This prevents a provider that
ignores cancellation from allowing more simultaneous calls. The root context
stops new admission. The scheduler neither persists nor replays pending provider
operations across restart; native run recovery remains authoritative.

The implementation and concurrency guarantees are documented in
`../core/MODEL_SCHEDULER_API.md`.
