---
name: data-answer
description: "Pick when the person asks about their own numbers (a spreadsheet, a CSV, an export, a log) and wants a figure, a comparison or a trend answered in the reply, or one chart of it. Not for building or collecting a dataset: use code-craft; not for how code behaves: use bug-hunt; not for a page of charts: use report-page."
---

# Data answer

Use this when the answer is a number about the person's own data: how much, how many, did it go up, which is largest. The result is a short reply with the number, how it was computed and what it does not show.

## 1. Size the ask

Decide first what the question needs, and scale the work to it:

- a lookup (one total, one count): one run over the data, the checks in step 2, a one-line answer;
- a comparison or a trend: the checks in full, the size of each group, a short table;
- a "why" question: say what the data can and cannot show, then answer the part it can.

When the question could mean two numbers (revenue before or after refunds, orders placed or shipped), take the common reading, say which one you took, and give the other in a line if it differs much.

## 2. Look at the data before stating a number

Before any figure, run over the data and look at:

- the row count, and whether it fits what the file should hold (a month of daily rows is about 30);
- gaps: empty cells in the columns you use, missing days or months;
- duplicates: the same row or the same ID twice;
- values of the wrong size: negatives where none can be, one entry ten times its neighbours, two currencies or units mixed, dates in the future, text where numbers belong;
- in a spreadsheet: total rows, hidden rows and notes mixed in with the data.

Say what you found and what you did with it (left out, kept, counted apart). Never drop rows quietly.

## 3. Say what the number means and does not mean

- Every number comes from a real run over the data: a query, a short script run as a command, or a formula in the sheet. No mental arithmetic beyond the trivial. Say in one line how it was computed: file, filter, date range.
- For work in several steps, write one short script per step; each step saves its result as a file (CSV for a table, PNG for a chart) and the next step reads that file. Files are the state; no notebook. End with the table in the reply, and read the chart file back so the person can open it.
- With a comparison, give the size of each side ("412 orders in March, 389 in April") and say when a side is too small to lean on.
- Two things moving together is a link, not a cause. Write "rose at the same time as", never "because of", unless the data comes from a test built to show the cause.
- Put each caveat next to the number it qualifies, not at the end.
- Round the way the person would read it; keep the exact figure at hand.
- If nothing can be run in this task, give the figures exactly as the file shows them, say they were not recomputed, and stop there. When that is because the Mac has nothing to run a script with, say so first in one plain line.

## Report

- the number, in the person's words and units;
- how it was computed, in one line;
- what the checks found and what was done about it;
- what the number does not show, and what was not checked.

## Pitfalls

- Reading a number off a preview or a summary row instead of computing it.
- Averaging averages; comparing percentages of different bases side by side.
- Mixing time zones or day boundaries.
- Answering for the whole from a filtered or partial file.
- Statistics words the person did not use, left unexplained.
