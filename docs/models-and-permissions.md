# Model, effort and permission defaults

`biv` opens a folder as a Biv Core client. The terminal screen has no model or
effort picker: it sends your words, with any tool limits or skills you named,
and Biv Core chooses the subscription route and effort through its model slots
([model slots](../core/README.md#model-slots)). No model identifier is
hardcoded in Biv, and Biv keeps no settings file for models.

## Model slots from the command line

`biv models slots` and `biv models default` print Biv Core's model slots and
its pinned default as JSON. `biv models slots set` and `biv models default set`
replace them with the JSON document piped on standard input. `run` and `plan`
take either `--model-slot NAME`, which lets Biv Core pick the slot's
subscription route by plan limits, or an explicit `--provider`, `--auth` and
`--model`; `--effort` sets the effort for that request.

## Folders and API-key billing

A client registered for the root scope `/`, such as the user's installation,
opens any absolute folder. With the `billing.api-key` grant it may submit on an
API-key route that was selected explicitly. The runtime must advertise
`runtime.clients.owner-scope.v1` and `runtime.models-catalog.v1`.

Other clients keep their exact workspace lists, and a client without
`billing.api-key` is refused on API-key routes. Assigning API-key billing to a
goal stays an operator decision. A capability still expires; the operator
re-issues it with `biv-core client register`.

## Builder permissions

The terminal screen sends no grants of its own. Biv Core applies its defaults
and asks before the actions listed under
[Safety and approvals](safety.md#when-biv-asks-first).

CLI `plan` uses investigation commands when command authority is enabled. The request
carries `investigation: true` and `allow_exec: true`, without file or memory
write grants. It can inspect the machine and connected devices without a
user-run shell. Commands execute normally; investigation is a task
purpose, not a read-only shell or sandbox. Explicit command restrictions and an
opt-in ask policy still apply. Goal leads, comparisons, reviews and memory extraction retain their
read-only contracts.

CLI `run` starts with workspace writes and trusted local command execution
enabled:

```sh
biv run --provider openai --auth oauth --model MODEL --prompt 'Implement the change'
biv run --provider openai --auth oauth --model MODEL --prompt 'Inspect the change' \
  --allow-write=false --allow-exec=false
```

CLI runs read all memory by default (`--memory all`; `--memory off` turns it
off) and never write it unless `--allow-memory-write` is supplied; memory is
written at session end and by a relay's own review. `plan` rejects file and
memory write grants; command execution defaults on for investigation.
`--allow-exec=false` restricts it. Closing comparisons never execute commands.
See [runtime controls](runtime-controls.md#memory-on-every-run).
Headless commands need `--model-slot` or explicit provider, auth and model flags.

Biv Core still owns enforcement. Biv submits its defaults through the same
documented request fields; it cannot enlarge a client's workspace, authority,
expiry or billing rights. It does not replace a task capability with a
management capability.

A relay keeps the template's actual file and command authority. A selected
memory scope may authorize the internal after action review to remember;
ordinary children and policy runs still need the template's explicit
memory-write authority.

Retry keeps the original task purpose, source references, selected intent and
evidence. Its file, command and ordinary memory-write authority is the
intersection of the original request and current settings. A comparison cannot
become command-capable investigation through retry. Model selection and output
limits follow the current choices; a recorded model-choice receipt is not
reused as a fresh choice.
