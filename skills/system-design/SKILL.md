---
name: system-design
description: "Pick when a choice about how something is built would be hard to reverse later: where data lives and who owns it, one program or several, what the work depends on, changing something other parts rely on, or moving a boundary because every change keeps touching many places. Rank the qualities that matter, weigh two or three options sized to the decision including changing nothing, keep the reason and name the check that will show it works. Not for deciding what to build: use idea-shape. Not for surveying what already exists: use case-study. Not for the look of anything people see: use design-research. Not for a small choice that is easy to change later: make it and say so."
---

# System design

Use this when the question is how parts are split, connected or stored and getting it wrong would be costly to undo. A choice that is easy to change later needs one line in the report, not this skill.

## 1. Rank what matters for this decision

- Write one sentence: what is being decided and what forces it now.
- Rank the qualities that matter here, for example ease of change, reliability, speed, running cost, safety of the person's data, simplicity. Without a ranking every option looks equally good.
- Read the real project, not a picture of it. Signs of a boundary in the wrong place: every change touches many places at once, one part reaches into another's insides, two parts depend on each other, one part everything imports, data owned by two places. Files that keep changing together are evidence of real coupling.

## 2. Options sized to the decision

- Lay out two or three options that really differ, and always include changing nothing or the smallest change. When only one way makes sense, say so and why the others do not fit.
- For each option: what a typical future change would touch, how it fails and how you would notice, what it costs to get there and to run.
- Look outward only for a new product or a new size of problem. Then take what comparable products do at this size from the cases the study recorded; when the study has none yet, run case-study first. Otherwise decide from the project itself.
- A part with a small surface that hides a lot of work usually beats many thin ones. Match boundaries to how the work changes. Do not design for a size the project does not have. When options are close, take the one that is cheaper to reverse.
- Changing something others rely on: add the new way first, move every user over, measure that nobody uses the old way, then remove it.
- Ask the person only when the options differ in something they will see or pay for, such as running cost or where their data is kept, in plain words with your pick first. Never ask them a technical question.

## 3. The choice, its reason and its check

- For a feature or a new product, record the result in the brief's study: the choice, why, and up to three rejected options, each with why it lost. For a smaller change, put the same in the brief's plan and the report.
- Name the check that will show the choice works, and run it after the last edit: a run, a measurement, a test through the real interface. A choice whose check did not run is reported as not checked.
- Write no decision file into the person's folder unless they asked for one.

## Checklist

- The decision is one sentence and the qualities are ranked.
- Changing nothing was weighed as a real option.
- Outward study happened only where the size called for it.
- The reason and the rejected options are recorded.
- The named check ran after the last edit, or is reported as not run.

## Report

Tell the person in one or two plain sentences what changes for them. Keep the reasoning in the brief and say what was not checked.

## Pitfalls

- A rewrite or a split into several programs to fix what one boundary would solve.
- Comparing an ideal new design with the messy current one.
- Choosing for a scale the project does not have.
- Turning a small choice into a long comparison.
