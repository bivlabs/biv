package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
)

type BrowserAction struct {
	ToolCallID  string                 `json:"tool_call_id"`
	Caller      string                 `json:"caller"`
	Action      string                 `json:"action"`
	Arguments   json.RawMessage        `json:"arguments"`
	URL         string                 `json:"url,omitempty"`
	Path        string                 `json:"path,omitempty"`
	InputSHA256 string                 `json:"input_sha256,omitempty"`
	Target      *browser.Target        `json:"target,omitempty"`
	CoveredBy   *browser.Target        `json:"covered_by,omitempty"`
	Server      *BrowserDevServer      `json:"server,omitempty"`
	Page        *browser.PageInfo      `json:"page,omitempty"`
	Snapshot    *BrowserSnapshotRecord `json:"snapshot,omitempty"`
	Find        *BrowserFindRecord     `json:"find,omitempty"`
	Text        *BrowserTextRecord     `json:"text,omitempty"`
	Screenshot  *BrowserScreenshot     `json:"screenshot,omitempty"`
	Wait        *browser.WaitResult    `json:"wait,omitempty"`
	Act         *BrowserActRecord      `json:"act,omitempty"`
	Console     *BrowserConsoleRecord  `json:"console,omitempty"`
	Baseline    *BrowserBaselineRecord `json:"baseline,omitempty"`
	Layout      *BrowserCheckRecord    `json:"layout,omitempty"`
	Contrast    *BrowserCheckRecord    `json:"contrast,omitempty"`
	browserLooks
	Error     string    `json:"error,omitempty"`
	At        time.Time `json:"at"`
	ElapsedMS int64     `json:"elapsed_ms"`
}

type BrowserSnapshotRecord struct {
	Generation  int                 `json:"generation"`
	Interactive bool                `json:"interactive,omitempty"`
	Depth       int                 `json:"depth,omitempty"`
	Root        string              `json:"root,omitempty"`
	Lines       int                 `json:"lines"`
	Refs        int                 `json:"refs"`
	Truncated   bool                `json:"truncated"`
	Frames      []browser.FrameInfo `json:"frames,omitempty"`
	SHA256      string              `json:"sha256"`
}

type BrowserFindRecord struct {
	Generation    int      `json:"generation"`
	SnapshotTaken bool     `json:"snapshot_taken"`
	Total         int      `json:"total"`
	Refs          []string `json:"refs"`
}

type BrowserTextRecord struct {
	Source    string `json:"source"`
	Bytes     int    `json:"bytes"`
	SHA256    string `json:"sha256"`
	Truncated bool   `json:"truncated"`
}

type BrowserScreenshot struct {
	browser.Shot
	Image images.Ref `json:"image"`
}

type BrowserConsoleRecord struct {
	Since    int    `json:"since"`
	Mark     int    `json:"mark"`
	Total    int    `json:"total"`
	Shown    int    `json:"shown"`
	Errors   int    `json:"errors"`
	Warnings int    `json:"warnings"`
	Lost     int    `json:"lost"`
	SHA256   string `json:"sha256"`
}

type BrowserBaselineRecord struct {
	Name           string      `json:"name"`
	Status         string      `json:"status"`
	Saved          bool        `json:"saved"`
	DiffRatio      float64     `json:"diff_ratio"`
	DiffPixels     int         `json:"diff_pixels"`
	Pixels         int         `json:"pixels"`
	Regions        int         `json:"regions"`
	BaselineSHA256 string      `json:"baseline_sha256"`
	CaptureSHA256  string      `json:"capture_sha256"`
	Diff           *images.Ref `json:"diff,omitempty"`
}

type BrowserCheckRecord struct {
	Checked int                `json:"checked"`
	Totals  map[string]int     `json:"totals"`
	Pass    bool               `json:"pass"`
	SHA256  string             `json:"sha256"`
	Items   []BrowserCheckItem `json:"items,omitempty"`
}

type BrowserCheckItem struct {
	Kind     string          `json:"kind"`
	Ref      string          `json:"ref"`
	Target   *browser.Target `json:"target,omitempty"`
	OtherRef string          `json:"other_ref,omitempty"`
	Other    *browser.Target `json:"other,omitempty"`
}

func layoutItems(report browser.LayoutReport) []BrowserCheckItem {
	var items []BrowserCheckItem
	for _, list := range [][]browser.LayoutIssue{report.Overlaps, report.Clipped, report.Overflowing} {
		for _, issue := range list {
			if issue.Ref != "" {
				items = append(items, BrowserCheckItem{Kind: issue.Kind, Ref: issue.Ref, Target: issue.Target,
					OtherRef: issue.OtherRef, Other: issue.OtherTarget})
			}
		}
	}
	return items
}

func contrastItems(report browser.ContrastReport) []BrowserCheckItem {
	var items []BrowserCheckItem
	add := func(kind string, list []browser.ContrastFinding) {
		for _, finding := range list {
			if finding.Ref != "" {
				items = append(items, BrowserCheckItem{Kind: kind, Ref: finding.Ref, Target: finding.Target})
			}
		}
	}
	add("failing", report.Failing)
	add("undetermined", report.Undetermined)
	return items
}

type BrowserMotionRecord struct {
	Frames     []string   `json:"frames"`
	IntervalMS int64      `json:"interval_ms"`
	Moving     bool       `json:"moving"`
	Distinct   int        `json:"distinct_frames"`
	Sheet      images.Ref `json:"sheet"`
}

type BrowserBaselineResult struct {
	browser.BaselineResult
	DiffImage *images.Ref `json:"diff_image,omitempty"`
}

type BrowserMotionResult struct {
	browser.MotionResult
	Sheet images.Ref `json:"sheet"`
}

type shotInput struct {
	Kind   string   `json:"kind"`
	Ref    string   `json:"ref"`
	X      *float64 `json:"x"`
	Y      *float64 `json:"y"`
	Width  *float64 `json:"width"`
	Height *float64 `json:"height"`
	Scale  float64  `json:"scale"`
	Size   string   `json:"size"`
	Theme  string   `json:"theme"`
}

func (input shotInput) request(kind string) (browser.ShotRequest, error) {
	if input.Kind != "" {
		kind = input.Kind
	}
	request := browser.ShotRequest{Kind: kind, Ref: input.Ref, Scale: input.Scale, Size: input.Size, Theme: input.Theme}
	if input.X != nil || input.Y != nil || input.Width != nil || input.Height != nil {
		if input.X == nil || input.Y == nil || input.Width == nil || input.Height == nil {
			return request, fmt.Errorf("%w: a region needs x, y, width and height", ErrInvalid)
		}
		request.Region = &browser.Rect{X: *input.X, Y: *input.Y, Width: *input.Width, Height: *input.Height}
	}
	return request, nil
}

func digest(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return "unhashable: " + err.Error()
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (r runTools) activeJournal() (*journal, error) {
	r.engine.mu.Lock()
	active, exists := r.engine.runs[r.run.ID]
	r.engine.mu.Unlock()
	if !exists {
		return nil, ErrNotFound
	}
	return active.journal, nil
}

func visiblePage(run Request, page browser.OpenRequest) bool {
	return run.Loop.Version == 1 && !run.unattended() && (page.Dev || page.HTML != "" || page.Masked && publicActs(run))
}

func maskRun(run Request) bool {
	return run.Loop.Version == 1 && !run.unattended() && run.Browser != nil && run.Browser.Allows("fresh")
}

func (r runTools) browserPage(ctx context.Context, call provider.ToolCall) (string, error) {
	policy := r.run.Request.Browser
	if policy == nil || !policy.Allows("fresh") && !policy.Allows("local") && !devPages(r.run.Request) {
		return "", fmt.Errorf("%w: browser pages were not selected", ErrInvalid)
	}
	switch call.Name {
	case "browser_act":
		if publicActs(r.run.Request) {
			break
		}
		fallthrough
	case "browser_console", "browser_baseline", "browser_layout", "browser_contrast", "browser_motion":
		if !devPages(r.run.Request) {
			return "", fmt.Errorf("%w: %s needs browser mode dev in a Work run with exec permission", ErrInvalid, call.Name)
		}
	}
	workspace, run := r.run.Request.Workspace, string(r.run.ID)
	action := BrowserAction{ToolCallID: call.ID, Caller: policy.Caller,
		Action: strings.TrimPrefix(call.Name, "browser_"), Arguments: call.Arguments}
	if maskRun(r.run.Request) {
		action.Arguments = browserJournalCall(call, r.maskedPage()).Arguments
	}
	if raw, ok := ctx.Value(privateBrowserInput{}).(provider.ToolCall); ok && raw.ID == call.ID && raw.Name == call.Name {
		call = raw
	}
	var result any
	var actErr error
	var attach []images.Ref
	started := time.Now()
	switch call.Name {
	case "show_in_browser", "browser_signins":
		return browserAside(ctx, r, call)
	case "browser_handoff":
		handoff, err := r.browserHandoff(ctx, call)
		if err != nil {
			actErr = err
			break
		}
		s := handoff.Snapshot
		result, action.URL = handoff, s.URL
		action.Snapshot = &BrowserSnapshotRecord{Generation: s.Generation, Lines: s.Lines, Refs: s.Refs,
			Truncated: s.Truncated, Frames: s.Frames, SHA256: s.SHA256}
	case "browser_open":
		var input struct {
			URL   string `json:"url"`
			Path  string `json:"path"`
			Size  string `json:"size"`
			Theme string `json:"theme"`
		}
		if err := decodeToolCall(call, &input); err != nil {
			return "", err
		}
		request := browser.OpenRequest{URL: input.URL, Size: input.Size, Theme: input.Theme,
			Interactive: policy.Priority == "interactive", Workspace: workspace, RunID: run, RequestID: call.ID,
			Loop: r.run.Request.Loop.Version == 1}
		switch {
		case input.URL != "" && input.Path == "" && browser.IsDevURL(input.URL):
			if !devPages(r.run.Request) {
				return "", fmt.Errorf("%w: a local dev-server page needs browser mode dev in a Work run with exec permission", ErrInvalid)
			}
			origin, devPort, err := browser.DevTarget(input.URL)
			if err != nil {
				return "", fmt.Errorf("%w: %v", ErrInvalid, err)
			}
			request.Dev = true
			action.Server = &BrowserDevServer{Origin: origin, Port: devPort}
		case input.URL != "" && input.Path == "":
			if !policy.Allows("fresh") {
				return "", fmt.Errorf("%w: public pages (mode fresh) were not selected", ErrInvalid)
			}
			request.Masked = maskRun(r.run.Request)
		case input.Path != "" && input.URL == "":
			if !policy.Allows("local") {
				return "", fmt.Errorf("%w: local pages (mode local) were not selected", ErrInvalid)
			}
			path, err := json.Marshal(map[string]string{"path": input.Path})
			if err != nil {
				return "", err
			}
			if request.HTML, err = r.engine.workspaceTools(workspace).ReadFile(ctx, provider.ToolCall{Name: "read_file", Arguments: path}); err != nil {
				return "", err
			}
			action.Path, action.InputSHA256 = input.Path, fmt.Sprintf("%x", sha256.Sum256([]byte(request.HTML)))
		default:
			return "", fmt.Errorf("%w: browser_open needs exactly one of url or path", ErrInvalid)
		}
		journal, err := r.browserJournal()
		if err != nil {
			return "", err
		}
		if request.Dev {
			if err := bindDevServer(ctx, r, &request, action.Server); err != nil {
				return r.recordAction(journal, &action, started, nil, fmt.Errorf("dev-server port %d: %w", action.Server.Port, err), nil)
			}
		}
		request.Visible = visiblePage(r.run.Request, request)
		request.Site.Notice = r.computerNotice
		if request.Masked {
			if r.engine.config.State != nil {
				request.Site.Store = r.engine.config.State.Consent
			}
			request.SaveDownloads = r.run.Request.AllowWrite
			r.engine.mu.Lock()
			request.Visits = &r.engine.runs[r.run.ID].visited
			r.engine.mu.Unlock()
		}
		info, err := browserPortsFor(r.engine).open(ctx, request)
		if err == nil && restrictedBrowserReceipt(r.run) {
			info.Path = action.Path
		}
		action.Page, action.URL, result, actErr = &info, info.URL, info, err
		return r.recordAction(journal, &action, started, result, actErr, nil)
	case "browser_snapshot":
		var input struct {
			Interactive bool   `json:"interactive"`
			Depth       int    `json:"depth"`
			Ref         string `json:"ref"`
		}
		if err := decodeToolCall(call, &input); err != nil {
			return "", err
		}
		snapshot, err := r.engine.Browser.Snapshot(ctx, workspace, run, browser.SnapshotRequest{
			Interactive: input.Interactive, Depth: input.Depth, Ref: input.Ref})
		result, actErr, action.URL = snapshot, err, snapshot.URL
		if err == nil {
			action.Snapshot = &BrowserSnapshotRecord{Generation: snapshot.Generation, Interactive: snapshot.Interactive,
				Depth: snapshot.Depth, Root: snapshot.Root, Lines: snapshot.Lines, Refs: snapshot.Refs,
				Truncated: snapshot.Truncated, Frames: snapshot.Frames, SHA256: snapshot.SHA256}
		}
	case "browser_find":
		var input struct {
			Text string `json:"text"`
			Role string `json:"role"`
		}
		if err := decodeToolCall(call, &input); err != nil {
			return "", err
		}
		found, err := r.engine.Browser.Find(ctx, workspace, run, browser.FindRequest{Text: input.Text, Role: input.Role})
		result, actErr, action.URL = found, err, found.URL
		if err == nil {
			record := &BrowserFindRecord{Generation: found.Generation, SnapshotTaken: found.SnapshotTaken, Total: found.Total, Refs: []string{}}
			for _, match := range found.Matches {
				record.Refs = append(record.Refs, match.Ref)
			}
			action.Find = record
		}
	case "browser_text":
		var input struct{}
		if err := decodeToolCall(call, &input); err != nil {
			return "", err
		}
		text, err := r.engine.Browser.Text(ctx, workspace, run)
		result, actErr, action.URL = text, err, text.URL
		if err == nil {
			action.Text = &BrowserTextRecord{Source: text.Source, Bytes: len(text.Text), SHA256: text.SHA256, Truncated: text.Truncated}
		}
	case "browser_screenshot":
		var input shotInput
		if err := decodeToolCall(call, &input); err != nil {
			return "", err
		}
		request, err := input.request("")
		if err != nil {
			return "", err
		}
		shot, err := r.engine.Browser.Screenshot(ctx, workspace, run, request)
		action.URL, actErr = shot.URL, err
		if err == nil {
			ref, err := r.storeImage(ctx, "browser-"+shot.Kind, shot.MediaType, shot.Data)
			if err != nil {
				actErr = err
			} else {
				record := &BrowserScreenshot{Shot: shot, Image: ref}
				action.Screenshot, action.Target, result, attach = record, shot.Target, record, []images.Ref{ref}
			}
		}
	case "browser_wait":
		var input struct {
			Text        string `json:"text"`
			TextGone    string `json:"text_gone"`
			Content     bool   `json:"content"`
			NetworkIdle bool   `json:"network_idle"`
			Timeout     int    `json:"timeout_seconds"`
		}
		if err := decodeToolCall(call, &input); err != nil {
			return "", err
		}
		waited, err := r.engine.Browser.Wait(ctx, workspace, run, browser.WaitRequest{Text: input.Text, TextGone: input.TextGone,
			Content: input.Content, NetworkIdle: input.NetworkIdle, Timeout: time.Duration(input.Timeout) * time.Second})
		action.Wait, action.URL, result, actErr = &waited, waited.URL, waited, err
	case "browser_act":
		var input struct {
			Action string  `json:"action"`
			Ref    string  `json:"ref"`
			Text   string  `json:"text"`
			Clear  bool    `json:"clear"`
			Submit bool    `json:"submit"`
			Value  string  `json:"value"`
			Key    string  `json:"key"`
			DX     float64 `json:"dx"`
			DY     float64 `json:"dy"`
		}
		if err := decodeToolCall(call, &input); err != nil {
			return "", err
		}
		checked, _ := ctx.Value(checkedBrowserTarget{}).(*browser.Impact)
		var site browser.SiteAccess
		if publicActs(r.run.Request) && r.engine.config.State != nil {
			site = browser.SiteAccess{Store: r.engine.config.State.Consent, Question: r.questionTool, CallID: call.ID, Notice: r.computerNotice}
		}
		acted, err := browserPortsFor(r.engine).act(ctx, workspace, run, browser.ActRequest{Site: site, Checked: checked, Action: input.Action, Ref: input.Ref,
			Text: input.Text, Clear: input.Clear, Submit: input.Submit, Value: input.Value, Key: input.Key, DX: input.DX, DY: input.DY})
		result, actErr, action.URL, action.Target = acted, err, acted.Snapshot.URL, acted.Target
		if covered := (*browser.CoveredError)(nil); errors.As(err, &covered) {
			action.CoveredBy = covered.Cover
		}
		if err == nil {
			action.Act = actRecord(acted)
		}
	case "browser_console":
		var input struct {
			Since int `json:"since"`
			Limit int `json:"limit"`
		}
		if err := decodeToolCall(call, &input); err != nil {
			return "", err
		}
		read, err := r.engine.Browser.Console(ctx, workspace, run, browser.ConsoleRequest{Since: input.Since, Limit: input.Limit})
		result, actErr, action.URL = read, err, read.URL
		if err == nil {
			action.Console = &BrowserConsoleRecord{Since: read.Since, Mark: read.Mark, Total: read.Total, Shown: len(read.Entries),
				Errors: read.Errors, Warnings: read.Warnings, Lost: read.Lost, SHA256: digest(read.Entries)}
		}
	case "browser_baseline":
		var input struct {
			shotInput
			Name      string  `json:"name"`
			Tolerance *int    `json:"tolerance"`
			MaxRatio  float64 `json:"max_ratio"`
			Update    bool    `json:"update"`
		}
		if err := decodeToolCall(call, &input); err != nil {
			return "", err
		}
		shot, err := input.request("viewport")
		if err != nil {
			return "", err
		}
		tolerance := browser.DefaultTolerance
		if input.Tolerance != nil {
			tolerance = *input.Tolerance
		}
		compared, err := r.engine.Browser.Baseline(ctx, workspace, run, browser.BaselineRequest{Name: input.Name, Shot: shot,
			Tolerance: tolerance, MaxRatio: input.MaxRatio, Update: input.Update})
		action.URL, actErr = compared.Capture.URL, err
		if err == nil {
			record := BrowserBaselineRecord{Name: compared.Name, Status: compared.Status, Saved: compared.Saved,
				DiffRatio: compared.DiffRatio, DiffPixels: compared.DiffPixels, Pixels: compared.Pixels, Regions: len(compared.Regions),
				BaselineSHA256: compared.Baseline.SHA256, CaptureSHA256: compared.Capture.SHA256}
			output := BrowserBaselineResult{BaselineResult: compared}
			if len(compared.Diff) > 0 {
				ref, err := r.storeImage(ctx, "browser-baseline-diff", compared.DiffType, compared.Diff)
				if err != nil {
					actErr = err
					break
				}
				record.Diff, output.DiffImage, attach = &ref, &ref, []images.Ref{ref}
			}
			action.Baseline, result = &record, output
		}
	case "browser_layout", "browser_contrast", "browser_style":
		var input pageCheckInput
		if err := decodeToolCall(call, &input); err != nil {
			return "", err
		}
		result, actErr = pageCheck(ctx, r, call.Name, input, &action)
	case "browser_motion":
		var input struct {
			shotInput
			Frames    int  `json:"frames"`
			Interval  int  `json:"interval_ms"`
			Tolerance *int `json:"tolerance"`
		}
		if err := decodeToolCall(call, &input); err != nil {
			return "", err
		}
		shot, err := input.request("viewport")
		if err != nil {
			return "", err
		}
		tolerance := browser.DefaultTolerance
		if input.Tolerance != nil {
			tolerance = *input.Tolerance
		}
		watched, err := r.engine.Browser.Motion(ctx, workspace, run, browser.MotionRequest{Shot: shot, Frames: input.Frames,
			Interval: time.Duration(input.Interval) * time.Millisecond, Tolerance: tolerance})
		action.URL, actErr = watched.URL, err
		if err == nil {
			ref, err := r.storeImage(ctx, "browser-motion", watched.SheetType, watched.Sheet)
			if err != nil {
				actErr = err
				break
			}
			record := &BrowserMotionRecord{IntervalMS: watched.IntervalMS, Moving: watched.Moving, Distinct: watched.Distinct, Sheet: ref}
			for _, frame := range watched.Frames {
				record.Frames = append(record.Frames, frame.SHA256)
			}
			action.Motion, result, attach = record, BrowserMotionResult{MotionResult: watched, Sheet: ref}, []images.Ref{ref}
		}
	default:
		return "", fmt.Errorf("%w: unknown browser tool", ErrInvalid)
	}
	journal, err := r.activeJournal()
	if err != nil {
		return "", errors.Join(actErr, err)
	}
	return r.recordAction(journal, &action, started, result, actErr, attach)
}

func (r runTools) recordAction(j *journal, action *BrowserAction, started time.Time, result any, actErr error, attach []images.Ref) (string, error) {
	action.At, action.ElapsedMS = r.engine.now(), time.Since(started).Milliseconds()
	if actErr != nil {
		action.Error = actErr.Error()
	}
	if err := j.append(Event{Kind: "browser_action", BrowserAction: action}); err != nil {
		return "", errors.Join(actErr, err)
	}
	if actErr == nil && len(attach) > 0 {
		r.engine.resultImages.put(r.run.ID, action.ToolCallID, attach)
	}
	if result == nil {
		return "", actErr
	}
	data, err := json.Marshal(result)
	return string(data), errors.Join(actErr, err)
}
