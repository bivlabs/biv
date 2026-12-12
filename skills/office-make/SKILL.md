---
name: office-make
description: "Pick when the deliverable is a Word, Excel, PowerPoint, PDF or Korean word-processor (HWP, HWPX) file, or one of them must be changed, and it must be built and checked. Not for a page shown in the reply: use report-page; not for how the prose reads: use natural-writing."
---

# Office make

Use this when the person wants a file they open in an office app, print or send. You can read Word, Excel, PowerPoint, PDF, HWP and HWPX files and see PDF pages as pictures; nothing built in writes them, so build a file with a script run as a command, using a library in the project's own environment.

## 1. Build by kind

| Asked for | Build with | How you can look at it |
| --- | --- | --- |
| Word | python-docx, or docx in JavaScript | as PDF pages, once converted |
| Excel | openpyxl, exceljs or excelize | its cells, read back |
| PowerPoint | python-pptx or pptxgenjs | as PDF pages, once converted |
| PDF | a PDF library, or a converted Word file | page by page |
| HWP, HWPX | no writer here | not at all |

Converting to PDF needs an office converter on the Mac (LibreOffice in headless mode). When the asked format can't be written, or can't be looked at, say so plainly and offer the nearest format you can build and check (for HWP, usually Word plus its PDF). Ask the person once which they want.

- Start from their template or earlier file when there is one; use its named styles, not hand formatting.
- Lists and headings use the real list and heading styles; never type a bullet, dash or "1." as text.
- Word: headings in order, page size and margins set, captions under figures, images at a set width.
- Excel: one table per sheet, frozen header row, number formats for money, dates and percentages, inputs marked, raw data and summary on separate sheets.
- PowerPoint: one message per slide, a title that states it, body at least about 18 pt, notes in notes.
- PDF to change: read it first; a locked file or scanned pages without text limit what can change.
- Write a new file; replace the person's original only when they asked. No macro-enabled formats unless asked.

## 2. Live formulas and fields

- A number that follows from other cells is a formula; typed numbers are inputs only.
- Libraries store a formula without its result, and your reader shows the stored result: empty or old until something recomputes. Recompute with the converter when it is there, then read the sheet back and compare the end totals with the same figures computed separately. A cell fed by a stale one can stay wrong, so check the last step of each chain.
- If nothing can recompute here, read the formulas back with the library, confirm each range covers every row, and report that results appear when the file is opened.
- Page numbers, a table of contents and cross-references are fields only a real office app updates. Insert the field, never a typed number, and report it as updating on open unless a converted PDF showed it right.

## 3. Verify the output

1. Reopen the saved file with your own reader: headings, tables, sheet names, slide count and a known sentence match the plan.
2. For anything visual, read every page of its PDF as pictures and look: cut-off text, overlaps, empty slides, missing Korean glyphs, tables split across pages.
3. Fix, then repeat from step 1. Only a check that ran after the last change counts.
4. A check that could not run (no converter, HWP output) is reported as not done. Never call that file checked.

## Report

The file's name and place; what it holds in a line or two; what was checked and how; what was not checked, and any field or formula that fills in only when opened.

## Pitfalls

- An edit that drops the original's styles, comments or tracked changes. Work on a copy.
- Fonts the reader lacks; Korean text needs a Korean font set explicitly.
- Taking the script's success message as proof the file is right.
- Three failed fixes for one problem: change the approach (another library, a simpler layout), not a fourth try.
