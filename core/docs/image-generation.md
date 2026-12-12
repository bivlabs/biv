# Subscription image generation

`runtime.image-generation.v1` adds the provider-managed `image_generation`
tool on the existing OpenAI OAuth route. The request remains an ordinary
Work run with actual write authority. No additional Request flag, image
credential store, API-key route or client opt-in is required.

The tool is absent from planning, read-only and reflection runs, other
provider/authentication routes, and `approval_policy: ask`. A hosted call
cannot obtain the exact local pre-action approval that policy requires.
The runtime never converts that constraint into implicit approval.
`approval_policy: guarded` keeps the tool: guarded asks only for dangerous local
calls, and a hosted image call is not one.

## Requests and reference images

The native definition is `{"type":"image_generation"}`. The provider manages
the image model and its available options. The runtime does not promise a
specific image model, dimensions, quality or transparency from the requested
description. It reports the decoded output's actual metadata.

Existing verified input attachments and `read_file` picture results supply
references for editing. The original image remains unchanged. A later result
is a new file, including when continuing a session after restart. A client
must still distinguish a request to generate or edit from a request to
explain or plan; tool availability does not authorize unrequested work.

## Storage and authority

An unscoped run publishes beneath `generated-images/` in its workspace.
A scoped delegated run uses `generated-images/` beneath an existing directory
inside its granted write scope. If no such directory is permitted, the
native tool is not offered. An exact file grant never becomes permission
to create a directory or sibling file.

Names derive from the run and native image-call identities. Publication
is exclusive: an existing file, symbolic link, directory or competing writer
cannot be replaced. Scope, current goal/workspace state and the normal
effect lease remain enforced. File-effect evidence is committed before
creating directories or temporary files, and the finished record distinguishes
`applied`, `not_applied` and `unknown`.

The returned image is fully decoded within the existing image limits:
PNG/JPEG, 6 MiB per image, at most 8000 pixels on a side and 20 million
pixels. One response is limited to eight images and 16 MiB in total. The
existing workspace-scoped immutable image store serves the validated result
through the same image access contract as other pictures.
Knowing its content hash does not grant another workspace access.

## Events and saved results

Progress uses `tool_call_preview`, followed by the ordinary hosted assistant
call, `tool_started` and a tool-result `message`. The name is
`image_generation`, and the assistant call has `hosted: true`.
The client must not execute it as a local function.

Successful `message.content` is JSON with these fields:

```json
{
  "status": "completed",
  "path": "generated-images/<run>-<call-digest>.png",
  "id": "<sha256>",
  "name": "<run>-<call-digest>.png",
  "media_type": "image/png",
  "bytes": 1660388,
  "width": 1254,
  "height": 1254,
  "file_saved": true,
  "outcome": "applied"
}
```

The same message's `result_images` carries the existing checked image
reference for the client's picture view. The path is workspace-relative.
Metadata comes from the actual decoded file rather than a requested size.

Image bytes remain transient during provider parsing and are stored as
files, never as base64 in the journal or durable model history. Native
image-call payloads are not replayed. Compaction retains verified image
references and opaque provider state without retaining image data URLs.
Old journal formats remain readable.

The saved result remains in model context as labelled engine-result data,
with verified image bytes supplied only to the outbound request. A normal
follow-up model turn can inspect and use the saved image before the run
settles, even when the provider produced an image only at response end.
This turn uses the existing run budget; no hidden extra allowance is added.
Older tool-result images retain the existing bounded attachment policy and
can be inspected again by reading their saved file.

`model_request.image_generation: true` records that a model request offered
the native tool. As with hosted search, that native tool is not a local
function in `tools_sha256`. Image calls do not consume hosted-search counts.

## Failure and interruption

An incomplete or cancelled response is not a generated-image success.
Once native image generation has started, an ambiguous stream failure
does not automatically replay that model call. Retrying a later inspection
uses its saved receipt and does not replay the completed file effect.
An interrupted or already performed hosted image also makes the failed run's
`retry_safe` false, without inventing a local write count. Incomplete image
diagnostics retain the observed known terminal status and encoded-result
length; unrecognized status values are represented by a digest. A later
successful request does not establish why an earlier request was incomplete.

Provider refusal, invalid image bytes and persistence failures produce no
successful image result. A persistence failure ends the run as failed and
records a tool error. If the workspace file was already published before
image-store or synchronization failure, the failed result preserves its
path, `file_saved` and actual file-effect outcome. It does not attach an
image reference that could not be stored. A saved file alone is not proof
that the final inspection or complete request finished.

No failure switches accounts, providers, models or billing routes.
Provider-reported usage remains reported usage; it does not establish
separate image billing details or zero quota consumption.

## Evidence

Local boundary tests exercise persistence, permissions, transport,
compaction, restart, isolation and failure semantics. They do not establish
live entitlement, adherence to requested artistic details or image quality.
Those require actual subscription generation, reference editing and direct
inspection through the client.
