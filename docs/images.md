# Making and editing images

In Work, describe the picture you want and what you will use it for. With a
supported GPT subscription route and permission to write files, Biv uses
the available image generation tool. It keeps the existing subscription
login; it does not silently switch to an API key or another account.

For example:

> Make a square illustration of a red toolbox on a plain background for the
> project guide. No lettering. Save it in this workspace.

A clear request is enough to start. For a plan or explanation, Biv answers
without generating a picture. If a required reference is missing, it asks
for that reference rather than inventing what it looks like.

## Changing an existing picture

Attach the source image or give its path in the workspace, then describe the
change and what must stay the same:

> Use this picture. Change the toolbox to blue and keep the shape,
> viewpoint and background. Save a new copy.

Biv reads the reference, produces a separate result and checks it against
the request. The original remains available. Generative edits can change
details you wanted to keep; the saved result is what must be inspected.

## Finding the result

The result includes its workspace-relative saved path in the conversation.
Tool execution stays in the detailed record. Use **Ctrl+O** to inspect that
record and **Ctrl+P** to open the result.

Biv reports the saved file's actual format and dimensions. A requested
size or rendering preference is not proof that the provider honored it.
When the provider does not identify the image model, Biv does not invent
one. A checkerboard drawn into a picture does not establish transparency.

## Limits and failures

The selected route must actually offer image generation. Permission to
write files does not turn a plan, an explanation or a design choice into
permission to create images. Unsupported routes remain explicit; Biv
does not buy access or change accounts to conceal the limitation.
An exact-action approval policy cannot preapprove a provider-hosted image
call, so the engine does not offer this tool under that policy.

Generation uses the subscription's allowance. A rounded usage percentage
that stays the same does not mean the request consumed nothing. A refused,
cancelled or unsaved result is not a completed image. Biv reports the
remaining problem instead of repeatedly generating the same request.
