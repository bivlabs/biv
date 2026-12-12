---
name: page-build
description: "Pick when building or changing a web page, screen or component people will see: start from the recorded direction, settle one primary action and every state before markup, take values from the direction, keep the accessibility and Korean text rules, then run it and look. Not for choosing a look that is still open: use design-research. Not for removing the machine-made look from a screen that works: use page-polish. Not for judging a finished page: use page-check."
---

# Page build

Use this for any change to what a page shows or how it behaves in the browser: a new page, a component, a form, a layout fix. The person judges the result by looking, so it has to hold in every state, not only with tidy sample data.

## 1. Before any markup

1. Read the recorded direction (the brief's study and the rules among its assumptions) and the project's existing look: theme variables, shared components, two or three screens like this one. Reuse them; never start a second palette or a parallel button.
2. A new page with no recorded direction gets no look chosen here: say that design-research comes first. A small change to a screen that already has a direction needs no new study.
3. Name the kind of surface (a tool used every day, a page that explains or sells, a shop or gallery) and write the single primary action in one line. Everything else is quieter than it.
4. Write a table of states for each part that shows data: empty, loading, error, long text, one item, many. Each row says what shows and what the person can do next. A row the page cannot reach yet is marked not checked, never dropped.

## 2. Build from the recorded direction

- Colour, type, spacing and radius come from the direction or the project's variables. A value with no source is a guess: trace it or leave it out.
- The person's own brand (logo, product photos, an existing site) owns colour and voice. References lend rhythm, spacing and hierarchy only.
- Fit borrowed proportions to the real text and counts: long Korean labels, or two items where the reference had twelve, change the grid. Never pad with filler or cut text to match a reference.
- Lay out with flex or grid and gaps, phone size first, no fixed heights on content. One spacing scale, at most two type families.
- Motion only where it explains a change: 200 ms or less for small feedback, up to 300 ms for a drawer or sheet, only `transform` and `opacity`, switched off under `prefers-reduced-motion`. None on actions people repeat all day or start from the keyboard.
- Nothing invented: no testimonials, numbers, ratings, logos or people. A section that needs proof the person has not given stays an empty, labelled slot. Every image is one the person supplied or has its source and licence in Biv's report.

## 3. Accessibility and text, then run it and look

- Native elements first: buttons act, links go somewhere, every input has a label, headings run in order, icon-only controls have a name, meaningful images have alt text.
- The keyboard reaches every action with a visible focus; a dialog keeps focus inside and returns it on close. Tap targets are at least 44 px at the phone size. An error sits beside its field; a disabled button says why.
- Text contrast at least 4.5:1, or 3:1 for large text and controls.
- Korean text: a Hangul-capable font named in the font stack (such as Pretendard Variable, SUIT, IBM Plex Sans KR or Noto Serif KR), `word-break: keep-all`, body text no smaller than 14 px, and the line heights and tracking of the recorded direction. Where it gives none: body 1.45 to 1.65, headings 1.15 to 1.25, tracking no tighter than -0.02em.
- Remove wrappers, borders, shadows and words that do no job.
- Run the project's own checks, serve the page, open it at the phone and desktop sizes and look at every row of the state table. For the full pass use page-check. Done means a look taken after the last edit.

## Report

What was built, the defaults chosen without asking, the source and licence of each image, and what was not checked.

## Pitfalls

- A new component where an existing one fits with a prop.
- Hiding overflow instead of fixing the layout.
- Forgetting empty and error states because the sample data is perfect.
- Overriding a library's internals instead of its supported variables.
