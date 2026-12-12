---
name: page-polish
description: "Pick for a working screen that reads as machine-made or could belong to any product: audit it against the recorded direction, change it in passes of a fixed order (structure, spacing, type, colour, states, motion) while what it does, holds and shows in which order stays, then render it again and compare. Not for building a new page or feature: use page-build. Not for choosing a look from scratch: use design-research."
---

# Page polish

For a working screen that looks as if nobody chose anything. Features, content and the order of sections are fixed; only how it looks and reads moves. The aim is a screen that clearly belongs to this product and no other.

## 1. Audit against the recorded direction

1. Serve the screen and capture it at the phone and desktop sizes, in both themes if it has two. Save these captures as a named baseline: the fixed picture of before.
2. Read the recorded direction in the brief's study. With none, a screen that needs a whole new look goes to design-research first; a screen with only a few faults keeps its present brand and colours.
3. Write one line per fault: what it is, where it sits, and why it hurts. Keep a line only if it breaks a rule of the direction or is plain on the capture, and try to argue it away before keeping it. Hierarchy and density are judged on the capture, never in the markup.
4. Faults that often mark a generated screen, with the reason each hurts: colour from no product's world (violet gradients, gradient-filled text, glows, frosted panels by default) says nothing about this one; rows of identical icon, title and sentence cards hide what matters most; emoji in place of icons look unfinished; small spaced-out capitals over every heading add noise; greeting or hype headlines and exclamation marks cost trust; figures and quotes without a source are invented.
5. Size the work from the list. Faults across several passes call for every pass; a handful get only their own fix; an empty list means saying the screen is sound and offering at most three small ideas.

## 2. Passes in a fixed order

Complete each pass over the whole screen before the next: structure, spacing, type, colour, states, motion. Structure leads because what the eye meets first decides how the rest reads.

- Structure: one element leads and the rest steps back; each headline says plainly what its section is for.
- Spacing: a single scale, matching gaps between siblings, room around the primary action.
- Type: two families at most, a few sizes with clear steps, Korean text set by the page-build rules.
- Colour: calm neutral chrome plus the one accent of the direction; richness goes into one spot from the product's own world.
- States: hover, focus, empty, loading and error look designed rather than left at the default.
- Motion: only where it explains a change, short, `transform` and `opacity` only, off under `prefers-reduced-motion`.

When a fix would need another design system or would change what the screen does, leave that line and put it in the report.

## 3. Render again and compare

- Capture again at the same sizes and themes and compare with the baseline. Each changed region must be one a pass set out to change.
- Go down the audit list; any line still visible is open.
- Where the direction cites a reference, set matching parts side by side and settle the first difference in this order: largest type, line height and tracking, ink levels, hairlines and radii, spacing, states and timing.
- Put a rival product's name on the screen in thought. If it would still fit, the work is not done.
- Three tries on one fault without success means a different approach or reporting it open. Then hand the screen to page-check.

## Report

The direction followed, a line or two per pass on what moved, the references used, ideas kept as suggestions, and what was not checked.

## Pitfalls

- Tidying into another template: neat and generic is still generic.
- Trading one fashionable look for the next.
- Taking a reference's layout or branding instead of its measured values.
- A second loud element; one bright spot per screen is enough.
- Changing a sound screen only so that something changed.
