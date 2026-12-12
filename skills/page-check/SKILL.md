---
name: page-check
description: "Pick when a rendered web page must be judged before visible work is called done, or when asked whether a page looks right: fresh captures at the phone and desktop sizes, both themes when the page has two, every state; each item passed, failed or not checked; alignment and contrast read from measured values. It reports and does not change the page. Not for building or changing a page: use page-build. Not for removing the machine-made look: use page-polish."
---

# Page check

Use this after anything visible in a browser was built or changed, or when the person wonders whether a page looks right. The result is a list in which every item is passed, failed or not checked, each backed by a capture or a measurement taken after the last edit. This skill reports; page-build or page-polish change the page.

## 1. Fresh captures at two sizes, both themes, every state

1. Serve the page through the project's dev server started in this run and wait for its ready line. A plain HTML file opens directly but with its scripts off, so states that need scripts go through the dev server.
2. Open it at the phone size (390 px, emulated as a phone with touch) and at the desktop size. Add the dark theme only when the page has one; a single-theme page is checked in that theme and the report says so.
3. Before each capture wait for a condition (the expected text, or no request in flight), never for time. Scroll once to the end so late images and reveal effects run, then capture the whole page. A section still blank is a finding.
4. Open every capture and look at it on its own. A blank band, an error page or the wrong theme makes it a bad capture: take it again.
5. Walk the states by pressing the real controls: empty, loading, error, long text, one item, many; an open menu or dialog. Capture each main control at rest and under hover. A failed load must not look like an empty list. Press Tab along the main path and watch focus move in a sensible order.
6. Read the page's console problems after each step.

## 2. Each item passed, failed or not checked

- After the last edit, sweep the page with the layout and contrast measurements: 390 and 1440 px wide, dark too when the page has it. Nothing scrolls sideways, overlaps or is cut off.
- Text contrast is at least 4.5:1, or 3:1 for large text.
- The primary action is plain and reachable at both sizes; targets are at least 44 px on the phone and 24 px on desktop; no text is tiny.
- Inputs have labels and icon-only controls have names (the sweep reports both); headings run in order: read them from the accessibility tree.
- Images load, keep their shape and carry alt text when they mean something.
- Both themes look intended: no invisible text, no white boxes left in dark.
- Motion: watch it run frame by frame; it finishes and nothing stalls halfway. The browser here cannot switch on reduced motion, so read the stylesheet's `prefers-reduced-motion` rule and report it as read, not watched.
- The console shows no new errors.
- Where the recorded direction cites a reference, compare matching parts in this order: largest type, line height and tracking, ink levels, hairlines and radii, spacing, states and timing.

An item Biv could not run or could not see is not checked, with the reason. No pass for a capture that was never opened.

## 3. Alignment and contrast from measured values

- Contrast comes from the contrast measurement, not from the picture; the sweep reads the painted background, images and gradients too. What it leaves undetermined: zoom in, judge it, and say the ratio was not measured.
- Alignment and spacing come from numbers: the boxes the layout measurement returns, the text boxes an offline rendering of a plain HTML file reports, and the values in the stylesheet. Edges meant to line up share a coordinate; gaps between siblings sit on the spacing scale. The picture only shows where to measure.
- With an approved baseline, compare against it and open every flagged region; the share of changed pixels never decides alone.

## Report

Failures first, each with its capture or measurement, the size and theme, and the likely cause in the code. Then what passed. Then what was not checked and why.

## Pitfalls

- Checking only desktop in light because that view opened first.
- Calling a capture checked without opening it.
- Trusting a passing measurement while the capture shows a clipped word.
- Fixing the page from here instead of reporting.
