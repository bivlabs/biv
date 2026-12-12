package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/provider"
)

type BrowserActRecord struct {
	Action     string                  `json:"action"`
	Ref        string                  `json:"ref,omitempty"`
	Detail     string                  `json:"detail"`
	Settled    bool                    `json:"settled"`
	Navigated  bool                    `json:"navigated"`
	Generation int                     `json:"generation"`
	Refs       int                     `json:"refs"`
	SHA256     string                  `json:"sha256"`
	Keyboard   *browser.KeyboardResult `json:"keyboard,omitempty"`
}

func actRecord(acted browser.ActResult) *BrowserActRecord {
	record := &BrowserActRecord{Action: acted.Action, Ref: acted.Ref, Detail: acted.Detail, Settled: acted.Settled,
		Navigated: acted.Navigated, Generation: acted.Snapshot.Generation, Refs: acted.Snapshot.Refs, SHA256: acted.Snapshot.SHA256}
	if acted.Keyboard != nil {
		keyboard := *acted.Keyboard
		keyboard.Path = nil
		record.Keyboard = &keyboard
	}
	return record
}

type browserLooks struct {
	Motion *BrowserMotionRecord `json:"motion,omitempty"`
	Style  *BrowserCheckRecord  `json:"style,omitempty"`
}

type pageCheckInput struct {
	Refs  []string `json:"refs"`
	Sweep bool     `json:"sweep"`
}

func pageCheck(ctx context.Context, r runTools, name string, input pageCheckInput, action *BrowserAction) (any, error) {
	if name == "browser_style" {
		return pageStyle(ctx, r, input, action)
	}
	if input.Sweep && (r.run.Request.Loop.Version != 1 || len(input.Refs) > 0) {
		return nil, fmt.Errorf("%w: sweep measures the whole page, in a loop run, without refs", ErrInvalid)
	}
	m, workspace, run := r.engine.Browser, r.run.Request.Workspace, string(r.run.ID)
	record := func(checked int, totals map[string]int, pass bool, report any, items []BrowserCheckItem) {
		check := &BrowserCheckRecord{Checked: checked, Totals: totals, Pass: pass, SHA256: digest(report), Items: items}
		if name == "browser_layout" {
			action.Layout = check
		} else {
			action.Contrast = check
		}
	}
	if input.Sweep {
		sweep := browser.LayoutSweep
		if name == "browser_contrast" {
			sweep = browser.ContrastSweep
		}
		report, err := sweep(ctx, m, workspace, run)
		if action.URL = report.URL; err == nil {
			record(report.Checked(), report.Totals, report.Pass, report, nil)
		}
		return report, err
	}
	if name == "browser_layout" {
		report, err := m.Layout(ctx, workspace, run, input.Refs)
		if action.URL = report.URL; err == nil {
			record(report.Checked, report.Totals, report.Pass, report, layoutItems(report))
		}
		return report, err
	}
	report, err := m.Contrast(ctx, workspace, run, input.Refs)
	if action.URL = report.URL; err == nil {
		record(report.Checked, report.Totals, report.Pass, report, contrastItems(report))
	}
	return report, err
}

const styleDescription = "Measure what the open page renders, to take a design direction from a reference instead of judging values from a picture: " +
	"font stacks weighted by characters and whether the page loaded them; type styles grouped by use (display, heading, body, small, ui, code) with family, size, weight, line height as a ratio and tracking in em; " +
	"exact colours from computed styles with their share of a small viewport capture, the rest reported as imagery; " +
	"the most frequent borders, corner radii, shadows, spacing values with their step (8, 4 or 0), and transition and animation durations and easings. " +
	"It measures at 390 and 1440 px wide, in dark too only when the page implements dark, then puts the page back. " +
	"It never accepts a consent banner: on a public page opened with url it presses a control clearly named as a decline, otherwise it hides the banner for the measurement; " +
	"consent is declined, hidden, none or wall (a layer still blocks the page, so say so). Every list keeps its most frequent values with a total."

func pageStyle(ctx context.Context, r runTools, input pageCheckInput, action *BrowserAction) (any, error) {
	if r.run.Request.Loop.Version != 1 || input.Sweep || len(input.Refs) > 0 {
		return nil, fmt.Errorf("%w: browser_style measures the whole page, in a loop run", ErrInvalid)
	}
	report, err := browser.MeasureStyle(ctx, r.engine.Browser, r.run.Request.Workspace, string(r.run.ID))
	if action.URL = report.URL; err == nil {
		action.Style = &BrowserCheckRecord{Checked: report.Texts(), Totals: report.Totals(), Pass: report.Consent != "wall", SHA256: digest(report)}
	}
	return report, err
}

func (r runTools) observeHTML(ctx context.Context, call provider.ToolCall) (string, error) {
	policy := r.run.Request.Browser
	if policy == nil || !policy.Allows("local") {
		return "", fmt.Errorf("%w: local browser observation was not selected", ErrInvalid)
	}
	var input struct {
		Path   string `json:"path"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	}
	if err := decodeToolCall(call, &input); err != nil {
		return "", err
	}
	journal, err := r.browserJournal()
	if err != nil {
		return "", err
	}
	path, err := json.Marshal(struct {
		Path string `json:"path"`
	}{input.Path})
	if err != nil {
		return "", err
	}
	reader := r.engine.workspaceTools(r.run.Request.Workspace)
	html, err := reader.ReadFile(ctx, provider.ToolCall{Name: "read_file", Arguments: path})
	if err != nil {
		return "", err
	}
	result, observeErr := r.engine.Browser.Observe(ctx, browser.HTMLRequest{
		HTML: html, Width: input.Width, Height: input.Height, Interactive: policy.Priority == "interactive",
		Loop: r.run.Request.Loop.Version == 1, Workspace: r.run.Request.Workspace, RunID: string(r.run.ID), RequestID: call.ID,
	})
	result.RequestedURL = "workspace:" + input.Path
	receipt := BrowserRead{ToolCallID: call.ID, Caller: policy.Caller, Operation: "observe",
		Path: input.Path, InputSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(html))), Result: result}
	if observeErr != nil {
		receipt.Error = observeErr.Error()
	}
	if err := journal.append(Event{Kind: "browser_read", BrowserRead: &receipt}); err != nil {
		return "", errors.Join(observeErr, err)
	}
	data, err := json.Marshal(receipt)
	return string(data), errors.Join(observeErr, err)
}

func (r runTools) browserJournal() (*journal, error) {
	r.engine.mu.Lock()
	active, exists := r.engine.runs[r.run.ID]
	r.engine.mu.Unlock()
	if !exists {
		return nil, ErrNotFound
	}
	active.journal.mu.Lock()
	attempts := active.journal.index.browserReads
	active.journal.mu.Unlock()
	if attempts > r.run.Request.Browser.MaxReads {
		return nil, fmt.Errorf("%w: browser read limit reached (%d attempts)", ErrInvalid, r.run.Request.Browser.MaxReads)
	}
	return active.journal, nil
}
