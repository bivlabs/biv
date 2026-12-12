---
name: report-page
description: "Pick when an answer reads better as one self-contained HTML page: a table, chart, comparison or small dashboard, with every number traceable to how it was computed. Not for Word, Excel, PowerPoint, PDF or HWP files: use office-make."
---

# Report page

Use this when prose would bury the point: comparing options, showing a trend, summarizing a data set, laying out a timeline, or a small dashboard. The output is one HTML file that opens anywhere with no network.

## Steps

1. **Compute first.** Work out every number at its source with a script you keep (a query, a small program run as a command). Save the script beside the page or embed it in a collapsed section. Every figure on the page must trace to it.
2. **Aggregate before embedding.** Up to 1,000 rows may go into the page as they are. Above 1,000 rows, the script aggregates (totals by day, week or category, top entries plus "other") and only the result goes in; no chart carries more than about 500 points. Link the source file instead of copying its rows, and say on the page which rows were grouped and how.
3. **Pick the form that answers the question.**
   - exact values to look up: a table;
   - change over time: a line chart;
   - comparing a few categories: a horizontal bar chart, sorted;
   - parts of a whole with few parts: a stacked bar, not a pie;
   - one headline figure: a large number with its comparison and date.
4. **Build one file.** Inline all CSS and any script. Draw charts as inline SVG or plain HTML and CSS bars; no chart library from a CDN, no remote fonts, no external images. Use system fonts.
5. **Lay it out.** Title that states the finding, not the topic. Then the key figure or chart, then the detail table, then a short "how this was computed" section with the data source, the date range, filters and the script.
6. **Check it.** Open the file in the browser at a desktop and a narrow width, take screenshots and look at them. Run the contrast check and the overlap check.
7. **Measure the chart.** Looking is not enough. Take a zoomed screenshot of each chart's region and measure in pixels: the zero line sits at zero; the longest and the shortest bar (or the highest and lowest point) are as long, against the plot's full length, as their values are against the axis maximum, within about 2 px; each label sits on its own bar. A mismatch is a bug in the drawing code; fix it and measure again.

## Design rules

- Label axes and units. Put the unit in the header, not in every cell.
- Right align numbers and use the same decimal places down a column.
- Direct labels beat legends when there are few series.
- One accent color for the thing that matters; grays for the rest. Keep it readable in light and dark if the page may be viewed in both (use prefers-color-scheme).
- Give each chart's CSS classes a unique prefix so styles for one block can't leak into another.
- Keep the page short enough to read in under a minute.

## Report

Where the page is, its finding in one line, what was measured and passed, and what was not checked (a width, a theme, a chart you did not measure).

## Pitfalls

- Numbers typed by hand into the page. Generate them.
- Thousands of raw rows pasted in, making a slow page no one scrolls.
- A chart that looks right but has a truncated axis, an unsorted bar order or bars off scale.
- Mixing time zones or day boundaries between data sources without saying so.
- Shipping a page you haven't opened in the browser.
