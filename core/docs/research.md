# Shared research tools

Biv Core owns source fetching and Chromium. Biv supplies Plan's selection
and presents the receipts. Other clients can select the same tools; they do not
need a second browser implementation.

## Public source text

`Request.research: true` exposes `read_source({"url":"https://..."})`.
It performs unauthenticated GET requests with no cookies, ambient HTTP proxy,
client credentials or JavaScript. It validates the entire DNS answer and dials
a selected public numeric address. Each redirect is checked again.

The limits are eight attempts per run, five redirects, twenty seconds,
4 MiB of text response body read and 256 KiB of retained UTF-8 text, counted
after decoding and conversion.

Text is decoded to UTF-8 the way a browser chooses the encoding: a byte order
mark, then the `Content-Type` charset, then, for HTML, a `<meta charset>` or
`<meta http-equiv="Content-Type">` declaration in the first 1024 bytes. With
none of them the body must be UTF-8. Charset labels follow the WHATWG Encoding
Standard (EUC-KR, Shift_JIS, GBK, Big5, windows-1252, ISO-8859-x, UTF-16 and
the rest); `us-ascii` and `iso-8859-1` read as windows-1252. A body labelled
with a legacy charset that is nonetheless UTF-8 with non-ASCII text is read as
UTF-8, the common case of a server default label on a UTF-8 page. An unknown
label, a charset without a decoder (ISO-2022-KR, HZ), bytes the charset leaves
undefined and an undeclared body that is not UTF-8 fail with an encoding error;
the text before the first bad byte is kept, never a replacement character.

An HTML or XHTML page becomes Markdown: headings, paragraphs, lists, tables,
links and pictures resolved to absolute URLs against the final URL (or the
page's `<base href>`), and code. Head, script, style, noscript, iframe,
navigation, SVG, canvas, template and form fields are dropped, and an inline
`data:` picture keeps only its alt text. HTML nested deeper than 512 elements
cannot be converted and fails. `read_source({"url":"...","raw":true})` returns
the page's markup instead, decoded to UTF-8 and under the same limits; `raw`
changes nothing for other text or documents. A receipt does not name the form:
its tool call's `raw` argument does.

A PDF, Office, OpenDocument, EPUB, HWP, notebook or picture response is kept
whole, up to 32 MiB, and read the way `read_file` reads a workspace file, with
the same `pages` and `images`; `text` is then the extracted text and `sha256`
its hash, and pictures go with the tool result.
Unsupported media/encoding, partial HTTP responses and interrupted reads remain
errors. `source_read` records the tool call, requested/final URL, observation
time, HTTP status, content type, exact retained text (the Markdown, markup
or extracted text the model received) and its SHA-256. The tool result is that
receipt as JSON with `<`, `>` and `&` written as themselves.
`complete` and `truncated` are independent: an interrupted read can be neither.

## Chromium selection

The optional request field is:

```json
{
  "browser": {
    "caller": "plan",
    "modes": ["search", "fresh"],
    "max_reads": 8,
    "priority": "interactive"
  }
}
```

`caller` is declared attribution on the trusted local API, not authenticated
identity. Modes are unique `search`, `fresh`, `profile`. The combined browser
attempt budget must be 1..24. Priority is `interactive` or `background`.
The engine copies the selection at admission; children inherit that selection.
These are per-run budgets, not a goal-wide or subscription cost limit.

`search_web({"query":"..."})` opens Bing search in a fresh Chromium profile.
Its text and links are candidates from a search page, not verified claims from
the linked sites. `read_page({"url":"https://...","mode":"fresh"})` reads a
rendered page. The model receives no arbitrary JavaScript, click, keyboard,
form-submission, sign-in or cookie-export API. When Chromium cannot show the
address, because its navigation aborts on a download or it settles with no
text (a PDF viewer), `read_page` reads the address once more as a public
source read and records a `source_read`. If that response is a document, the
call returns the document read, taking `pages` and `images` as above; otherwise
the browser's own observation stands. The `browser_read` stays recorded.

## Hosted web search

With `runtime.hosted-search.v1`, a run whose browser selection includes
`search` searches through its route's own hosted search where the route's
subscription includes one, and is not given `search_web`, so the model has one
search tool for the job:

- ChatGPT subscription (OpenAI OAuth Responses): the request adds the hosted
  tool `{"type":"web_search"}`. Each `web_search_call` output item (a
  search, or a page it opened or searched) becomes a hosted call named
  `web_search` whose arguments are the item's `action` and whose result is
  `{"status","action","citations":[{"url","title","text"}]}`: the
  `url_citation` annotations of the turn's answer with the answer text each
  one covers (indices in characters). Every search of a turn carries the same
  citations; an answer that cites in a later turn than its search records none.
  A `failed` item is a failed result, not a broken stream.
- Claude subscription (Claude Code route): Claude Code starts with
  `--tools WebSearch`, plus `WebFetch` when the run may also read public pages
  (`research: true` or browser mode `fresh`). The tools stay out of
  `--allowedTools`, so Claude Code asks the core's permission tool before each
  call; each `WebSearch` or `WebFetch` call and its result text, which Claude
  Code produces with its own sub-request, become hosted calls under those
  names.
- API keys never get hosted search: the provider bills it per call. They keep
  `search_web`, as does a route without one.

A run's hosted calls are capped by the selection's `max_reads` (1..24),
counted apart from Chromium attempts. On the ChatGPT route the core stops
offering `web_search` once that many calls are recorded; the provider runs
the searches of one response itself, so the response that reaches the cap may
pass it. On the Claude Code route the permission tool refuses every web call
past the cap. Once the cap is used, the run has no search tool.

When a hosted search fails on the ChatGPT route, the rest of the run gets
`search_web` instead (a new `context_prefix` records the changed tools).
Claude Code keeps its tools for the whole run, so there a failed search is
only its error result.

On the next turn the ChatGPT route replays its own `web_search_call` items from
the answer's provider state, without their `id` (the stored item it names
does not exist with `store: false`), as the official subscription client sends them. A hosted
call without that state, or from another route, goes back to any route as
assistant text: `[hosted <name> <arguments>]` and its result.

Each visit uses an owned Chromium process with `--headless=new`, private CDP
pipes and a separate data directory. There is no debugging TCP port or
attachment to the everyday Chrome profile. Fresh profiles are removed after
their process exits. A normal close lets Chromium flush its own profile.
Cancellation terminates the owned process group.

Browser work is serialized within the engine. Pending interactive reads run
before pending background reads without interrupting a read already in
progress. Persistent profiles also have an OS file lease shared with the
explicit administrator login command.

## Setup

Install a dedicated Chromium executable, such as Chrome for Testing. This is
an external program; the Go runtime and tests have no browser library
dependency. Installation is explicit, not a startup or tool-call side effect.

```sh
biv-core browser configure --executable "/absolute/path/to/Google Chrome for Testing"
biv-core browser status
```

Configuration is under the selected Biv Core data directory's `browser`
directory. Missing configuration produces an error, never an implicit browser
installation, everyday-profile attachment or alternate mode.

A loop run is the exception. With no configured browser it uses one already
installed on the Mac (Chrome, Edge, Brave or Chromium, in that order), or the
build that `biv setup` downloaded. What it finds is never saved as
configuration, so every other run still needs the configured browser.

When a browser executable is configured, the runtime records `browser_capability`
and exposes its path as data to the model. Already-authorized `run_command`
processes receive the same value as `BIV_CORE_CHROMIUM`; inherited values cannot
override it. This supports browser-backed project tests without granting another
model-issued command, exposing profiles or attaching to the user's browser.
The test command and its dependencies remain trusted host code under the
existing command contract. Use owned temporary headless profiles and bounded
cleanup. Configuration alone is not evidence that a particular render passed.

For a separately authorized persistent profile, the owner runs:

```sh
biv-core browser profile create research --origin https://example.com
biv-core browser profile login research
biv-core browser profile ready research
```

Only `profile login` opens a visible browser. It is an explicit owner-operated
setup command, never a model tool. The owner completes sign-in and closes this
separate browser before marking the profile ready. Readiness is an
administrator assertion, not proof of a live account session. A website's
expired sign-in page is returned as observed; Biv Core never signs in itself.

Profile reads require mode `profile` and the exact `profile` name in the run's
browser selection. A pending profile is unavailable. Its configured HTTPS
origins bound page and subresource requests; missing supporting origins can
therefore produce a partial read. Profile names never accept filesystem paths.
The profile belongs to the machine running Biv Core.

Biv does not yet give profile-mode access to its callers: it rejects profile-mode submissions at its
application boundary, including Work requests; changing mode cannot bypass the
pending allocation. The shared engine capability remains available to explicitly
authorized clients.

## Observation and limits

`browser_read` contains:

- `tool_call_id`, declared `caller`, `operation` (`read` or `search`) and search
  `query` when present;
- requested/final URL, `fetched_at`, mode (`fresh` or `profile`) and profile name;
- title, retained rendered text, bounded links and SHA-256 of the text;
- `settled`, `blocked_requests`, `complete`, `truncated`, and an optional error.

The event sequence and run ID identify the original receipt. Clients preserve
the full event JSON, including unknown fields. A search row is labelled from
`operation`, even though its browser profile mode is `fresh`.

Each read has a 35-second deadline including its queue wait. It retains at
most 256 KiB of rendered UTF-8 text and 100 links from the first 300 anchors.
The main page's CDP `networkIdle` lifecycle marks settling, not universal
application completion. Blocked requests, text truncation or a failure prevent
`complete: true`; a useful partial text is still retained when available.

The request gate permits GET/HEAD to selected HTTPS destinations, rejects
other methods, denies downloads and HTTP authentication challenges, dismisses
dialogs, bypasses service workers and blocks WebSocket URLs. Additional worker
or cross-process frame targets remain paused and make the observation partial.
No external-facing action tools are exposed by this capability.

This is restricted research on a trusted host, not OS isolation or a proof that
every GET is free of website side effects. Chromium manages its own DNS;
the source reader's pinned-public-address guarantee does not apply to Chromium.
Pages whose content needs POST queries, workers, embedded frames, challenges or
interactive sign-in may remain partial or unavailable. There is no silent
fallback to another mode.

## Browser pages: snapshot, refs and screenshots

Features `runtime.browser-snapshot.v1` (page tree and refs)
and `runtime.browser-screenshot.v1` (screenshots and zoom).
A selection with mode `fresh` or `local` also offers a page that stays open for
the run, so refs from one call can be used by the next:

| Tool | Arguments | Result |
|---|---|---|
| `browser_open` | `url` (fresh) or `path` (local), `size`, `theme` | page: mode, URL, title, view, `settled`, `blocked_requests` |
| `browser_snapshot` | `interactive`, `depth` 1..64, `ref` (subtree) | `tree`, `generation`, `refs`, `lines`, `truncated`, `frames`, `sha256` |
| `browser_find` | `text`, `role` | up to 20 `matches` (ref, role, name, frame, line) and `total` |
| `browser_text` | none | main text (`source`: main, article or body), `sha256`, `truncated` |
| `browser_screenshot` | `kind`, `ref`, `x`/`y`/`width`/`height`, `scale` 1..4, `size`, `theme` | the image, attached to the tool result, and its receipt |
| `browser_wait` | one of `text`, `text_gone`, `content`, `network_idle`; `timeout_seconds` 1..30 | `condition`, `met`, `elapsed_ms` |
| `browser_style` (loop runs) | none | `consent`, `dark`, `fonts`; per width and theme `types` by use, `colors` with `share` and `imagery`, `borders`, `radii`, `shadows`, `spacing` with `spacing_step`, `durations`, `easings`; each list keeps its `items` with a `total` |

`browser_style` measures at 390 and 1440 px wide, in dark too only when the
page's computed colours change with the colour scheme, then puts the page back.
It never accepts a consent banner. On a headless `fresh` page, where only GET
and HEAD leave and the profile is thrown away, it presses a button clearly named
as a decline; otherwise it hides the banner for the measurement and undoes that
afterwards. `consent` is `declined`, `hidden`, `none` or `wall` (a layer still
covers the page's centre).

A snapshot line reads `- button "Send" [ref=s2e3]`. Lines carry the role, name,
state (`[level=1]`, `[checked=true]`, `[disabled]`, a link's `[url=...]`, a
textbox's `[value=...]`) and a ref. Frames are merged at their iframe:
`[frame=f1 "https://..."]`, or `[frame=f2 not read: reason]`. Cross-process
frames get the same request gate before they run. The tree is capped at 48 KiB.

A ref is trusted only on the snapshot that issued it: `s2e3` is element 3 of
snapshot 2. A ref from an earlier snapshot, a ref after the main document
navigated, or a ref whose element is gone returns a stale-ref error that tells
the model to snapshot again. The engine maps refs to Chromium's backend node
IDs; it writes nothing into the page.

Screenshots cover what the tree cannot: canvas, text inside images,
overlapping layers, layout and colour. `kind` is `viewport`, `full_page`,
`element` (by `ref`) or `region` (CSS pixels of the page, zoomed at scale 2 by
default, up to 4, for small text and detail). The fixed sizes are:

| Size | CSS viewport | Device scale | Viewport image |
|---|---|---|---|
| `desktop` (default) | 1280 x 800 | 1 | 1280 x 800 px |
| `mobile` | 390 x 844, mobile viewport | 2 | 780 x 1688 px |

`theme` is `light` (default) or `dark`, emulated with `prefers-color-scheme`.
A size or theme given to `browser_open` or `browser_screenshot` stays for the
page's later actions. A capture is cut to 8000 pixels high and 20 megapixels
and marked `truncated`; a capture wider than 8000 pixels is refused. Above
3 MiB it is taken again as JPEG at quality 80.

The image is stored scoped to the run's workspace (`GET /v1/images/{id}`) and
attached to the tool result message as `result_images`. Each model call carries
the newest three tool-result images (6 MiB at most); older ones stay in the
journal and the store, and their results say they are no longer attached. Every
route carries them inside the tool result: OpenAI as `input_image` items of the
`function_call_output`, Anthropic as `image` blocks of the `tool_result`, and
the Claude Code route as MCP `image` content, which Claude Code turns into
image blocks for its model.

Waits are conditions, never time alone. `text` and `text_gone` watch the main
document's rendered text, and `content` waits until anything is rendered. These
use a mutation observer in the engine's isolated world. `network_idle` means no
request in flight for 500 ms, the same window as Chromium's own `networkIdle`.
Every wait has a 1..30 second bound, and a condition not met in time is an
error.

The page keeps the read boundaries. It is an owned Chromium process on private
pipes with a fresh, deleted profile. Public pages get GET/HEAD to public
HTTPS only, and nothing is clicked or typed. Downloads, authentication
challenges, dialogs and WebSockets are refused. A `local` page renders a
workspace file offline with its scripts disabled. Profile mode is not offered
here: it stays on `read_page` for explicitly authorized clients. A page holds
the run's browser slot. It closes when the run ends, after two idle minutes,
when the run opens another page, or when the run calls `read_page`,
`search_web` or `observe_html`. Each action has a 35-second bound.
`browser_open` counts toward `max_reads`.

Each call journals a `browser_action` event, the action record that later
evaluation reads:

```json
{"kind":"browser_action","browser_action":{
  "tool_call_id":"call-7","caller":"plan","action":"screenshot",
  "arguments":{"kind":"element","ref":"s2e3"},"url":"https://...",
  "target":{"role":"img","name":"Quarterly revenue chart"},
  "screenshot":{"media_type":"image/png","bytes":5120,"width":200,"height":100,
    "sha256":"...","kind":"element","ref":"s2e3",
    "clip":{"x":40,"y":1500,"width":200,"height":100},"scale":1,
    "view":{"size":"desktop","width":1280,"height":800,"device_scale":1,"mobile":false,"theme":"light"},
    "url":"https://...","truncated":false,"taken_at":"...","image":{"id":"...","media_type":"image/png","bytes":5120,"width":200,"height":100}},
  "at":"...","elapsed_ms":84}}
```

`action` is `open`, `snapshot`, `find`, `text`, `screenshot` or `wait`.
`arguments` is the model's input as given. One summary field matches the action:

- `page`: mode, requested and final URL, title, view, `settled`, `blocked_requests`.
- `snapshot`: generation, lines, refs, `truncated`, frames and the tree's SHA-256.
- `find`: generation, total and matched refs.
- `text`: source, bytes and SHA-256.
- `screenshot`: the receipt above.
- `wait`: condition, `met`, elapsed and limit.

An open of a workspace file also has `path` and `input_sha256`, an element
screenshot has `target` (see the local QA records below), and a failure has
`error`. Page bodies stay in the tool result message, not in the record.

The stage-0 local fixture pages are in `internal/browser/fixtures_test.go`:
index, same- and cross-process frames, overlay, canvas text, dark theme, late
content and a blocked POST. `go test -tags browser_live` with
`BIV_CORE_TEST_CHROMIUM` runs them against a real Chromium.

## Work local QA: dev server, actions, console and visual checks

Feature `runtime.browser-local-qa.v1` (local web QA). Mode `dev`
is for Work runs that check the web app they built. Only a run with mode
`work`, `allow_exec` and `dev` in its browser selection gets it. A Plan run,
or a Work run without exec, is offered none of these tools, and calling one
anyway, or opening a loopback URL, is an error. Public pages keep GET/HEAD and
no clicking, and profile mode is unchanged.

`browser_open` with `url` `http://127.0.0.1:PORT/...` or
`http://localhost:PORT/...` (https too) opens a dev page. Before Chromium
starts, the engine checks who owns the port:

1. It lists the running processes started in the run's workspace by the run,
   by a run of its task tree, or by a run of its goal. Processes come from
   `process_start`; the owner's own shell processes are excluded. A server
   that a task child or an earlier goal run started is still running only if
   it was started with `keep` (`runtime.process-lifetime.v1`).
2. It reads the TCP sockets listening on the port with `/usr/sbin/lsof -nP -w
   -iTCP:PORT -sTCP:LISTEN -Fp`.
3. Every listener's process group must be one of those processes. Each process
   the engine starts leads its own group, and a server's workers inherit it.
   One foreign listener refuses the open.

The open records `server` (origin, port, process ID, PID and the starting
run). Nothing listening, or a listener the work did not start, is an error
recorded with the open. The check runs when the page opens. The page lives at
most as long as the run, and its request gate stays on that one origin. lsof
sees this user's processes, so a listener of another user does not count as
owned, and the open is refused.

A dev page runs its scripts. Every request goes through the gate:

- Any method is allowed to the dev server's scheme and port on 127.0.0.1 or
  localhost, and to the page's own `data:` and `blob:` documents.
- Everything else is refused, counted in `blocked_requests` and listed by
  `browser_console`.
- Chromium resolves no other host name, so the dev server's own WebSockets
  (hot reload) work and no other WebSocket can connect.
- Dialogs are dismissed, and workers stay paused, both reported. Downloads stay
  refused.

This fence keeps the QA hermetic; it is not a sandbox for a run that can
already run commands.

| Tool | Arguments | Result |
|---|---|---|
| `browser_act` | `action` click, hover, type, select, key or scroll; `ref`; `text`, `clear`, `submit`; `value`; `key`; `dx`/`dy` | `detail`, `settled`, `navigated` and the page's new `snapshot` |
| `browser_console` | `since` (a mark), `limit` 1..100 | `entries`, `mark`, `total`, `errors`, `warnings`, `lost`, `blocked_requests` |
| `browser_baseline` | `name`; capture as `browser_screenshot` (kind default viewport); `tolerance` 0..255; `max_ratio` 0..1; `update` | `status` saved, same, changed or size_changed; `diff_ratio`, `regions`; a diff image attached |
| `browser_layout` | `refs` (up to 50) or none for every visible element | `overlaps`, `clipped`, `overflowing`, `horizontal_overflow`, `totals`, `pass` |
| `browser_contrast` | `refs` or none | `failing`, `undetermined`, `totals`, `pass` |
| `browser_motion` | capture as `browser_screenshot`; `frames` 2..12; `interval_ms` 50..2000; `tolerance` | per-frame `changed_from_previous` and `regions`, `moving`, `distinct_frames`, `changed_area`; a contact sheet attached |

Actions work on dev pages only: read, act, read again. An action takes a ref
from the latest snapshot:

- A click or hover goes to the centre of the element's visible part, after
  scrolling it into view. If another element covers that point, nothing is
  done and the error names the cover, an overlap found by acting.
- `type` focuses the element, `clear` selects its value first, and `submit`
  presses Enter.
- `select` picks an option by value or label and fires `input` and `change`.
- `key` takes Enter, Tab, Escape, Backspace, Delete, Space, the arrows, Home,
  End, PageUp, PageDown or one character, after `Shift+`, `Control+`, `Alt+`
  or `Meta+`.
- `scroll` with a ref alone brings the element into view; `dx`/`dy` send a
  wheel there or at the viewport centre.

After the action the engine waits up to 5 s for it to settle: two frames, no
request in flight for 500 ms, and a navigation's load. It then snapshots the
page. The result carries that snapshot, so its generation replaces every
earlier ref, and an old ref fails as stale.

`browser_console` lists the dev page's problems:

- console errors and warnings (with source line);
- uncaught exceptions;
- browser log errors;
- failed requests, HTTP responses of 400 and above, and requests refused for
  leaving the dev server;
- dismissed dialogs and paused workers.

Entries are numbered. `mark` is the newest number; passing it back as `since`
returns only later entries. The page keeps its newest 200, and `lost` counts
the ones after `since` that are gone. Console text is page content, not
instructions.

The visual checks measure in code and work on workspace pages, dev or local:

- **Baseline.** A lossless capture is compared with a named baseline the engine
  keeps under its data directory: `browser/baselines/<sha256(workspace)[:32]>/
  <name>.png` and `<name>.json`. It is never in the user's files. The first
  capture under a name is saved and reported `saved`. A pixel differs when a
  channel differs by more than `tolerance` (default 8). `diff_ratio` is the
  share of such pixels, and the status is `same` while it is at most
  `max_ratio` (default 0). Changed pixels are gathered on a 16 px grid and
  joined into up to 12 `regions` (CSS pixels from the capture's corner). When
  any pixel differs, a diff image (changes red over the faded capture) is
  stored like a screenshot and attached. A different size is `size_changed`.
  A baseline is compared only with captures of the same kind, size and theme.
  `update` replaces it.
- **Layout**, at the current size and theme:
  - sibling boxes that overlap; fixed and sticky layers are skipped, as they
    are meant to overlay;
  - elements with overflow `hidden` or `clip` whose content is larger than
    their box (`text-overflow: ellipsis` noted);
  - when the page is wider than the viewport, the outermost elements past its
    right edge.

  With `refs`, overlap is checked between any two of them. Findings carry an
  element label (tag, id, classes, text start), the ref when given, boxes in
  CSS pixels of the page and the amount.
- **Contrast.** For each visible element with its own text, the computed text
  colour is composited over the background colours behind it (alpha and
  opacity, over a white canvas). It is then rated with the WCAG relative
  luminance formula. Text below 4.5:1 fails, or below 3:1 for large text
  (24 px, or 18.66 px and bold). Text over a background image or gradient is
  `undetermined`, and disabled controls are exempt (WCAG 1.4.3).
- **Motion.** The page is captured `frames` times, one every `interval_ms` of
  real time (the window is at most 10 s). Time is what is observed, so the
  wait is real; `at_ms` records when each frame was taken. Consecutive frames
  are diffed like a baseline. One contact sheet of the frames, left to right
  then down, with changes outlined in red, is attached.

Each call journals a `browser_action` with its summary:

- `act`: action, ref, detail, settled, navigated, generation, refs and the
  tree's SHA-256.
- `console`: since, mark, counts and the entries' SHA-256.
- `baseline`: name, status, ratio, pixel counts, both SHA-256s and the diff
  image.
- `layout` and `contrast`: checked count, totals, pass and the report's
  SHA-256.
- `motion`: frame SHA-256s, interval, moving, distinct frames and the sheet.

Records name elements without their refs, so a client can show
`clicked button "Send"` instead of `s2e4`. An act and an element screenshot
record `target`: the element's `role` and accessible `name`, cut to 80
characters, as the snapshot its ref came from had them. A click or hover
refused because another element covers its point records that element as
`covered_by` when it or an ancestor had a ref in the same snapshot. `layout`
and `contrast` add `items`, one per finding reported by ref: `kind`
(`overlap`, `clipped`, `overflow`, `failing` or `undetermined`), `ref`,
`target` and, for an overlap, `other_ref` and `other`. The tool results the
model reads do not change.

```json
{"kind":"browser_action","browser_action":{
  "tool_call_id":"call-12","caller":"work","action":"act",
  "arguments":{"action":"click","ref":"s2e4"},"url":"http://127.0.0.1:5173/",
  "target":{"role":"button","name":"Send"},
  "act":{"action":"click","ref":"s2e4","detail":"clicked s2e4 at 640,212",
    "settled":true,"navigated":false,"generation":3,"refs":18,"sha256":"..."},
  "at":"...","elapsed_ms":212}}
```

A dev open also records `server`. The fixture dev server and its pages are in
`internal/browser/dev_live_test.go`, and the engine-level check is
`internal/core/browser_dev_live_test.go`.

## Biv

```sh
biv plan --provider openai --auth oauth --model MODEL \
  --prompt "Investigate the original intent" --research \
  --browser search --browser fresh --browser-caller plan --browser-limit 8
```

`--browser-priority background` is available for scheduled callers. The
browser flags do not grant workspace writes, command execution or profile
access. Biv does not install/start Chromium or read its profile files.

## References

The implementation uses protocol principles rather than browser-library code.

- Chrome headless: https://developer.chrome.com/docs/chromium/headless
- Chrome for Testing metadata: https://googlechromelabs.github.io/chrome-for-testing/
- CDP: https://chromedevtools.github.io/devtools-protocol/
- Default-profile debugging restriction:
  https://developer.chrome.com/blog/remote-debugging-port
- Go HTTP transport: https://pkg.go.dev/net/http
- IANA IPv4 special-purpose registry:
  https://www.iana.org/assignments/iana-ipv4-special-registry/iana-ipv4-special-registry.xhtml
