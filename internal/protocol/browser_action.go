package protocol

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

type BrowserView struct {
	Size        string  `json:"size"`
	Width       int     `json:"width"`
	Height      int     `json:"height"`
	DeviceScale float64 `json:"device_scale"`
	Mobile      bool    `json:"mobile"`
	Theme       string  `json:"theme"`
}

type BrowserRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type BrowserPage struct {
	Mode         string      `json:"mode"`
	RequestedURL string      `json:"requested_url,omitempty"`
	Origin       string      `json:"origin,omitempty"`
	URL          string      `json:"url"`
	Title        string      `json:"title,omitempty"`
	View         BrowserView `json:"view"`
	Settled      bool        `json:"settled"`
	Blocked      int         `json:"blocked_requests"`
	OpenedAt     time.Time   `json:"opened_at"`
}

type BrowserDevServer struct {
	Origin    string `json:"origin"`
	Port      int    `json:"port"`
	ProcessID string `json:"process_id"`
	PID       int    `json:"pid"`
	RunID     string `json:"run_id"`
}

type BrowserFrame struct {
	Frame  string `json:"frame"`
	URL    string `json:"url,omitempty"`
	Merged bool   `json:"merged"`
	Reason string `json:"reason,omitempty"`
}

type BrowserSnapshotSummary struct {
	Generation  int            `json:"generation"`
	Interactive bool           `json:"interactive,omitempty"`
	Depth       int            `json:"depth,omitempty"`
	Root        string         `json:"root,omitempty"`
	Lines       int            `json:"lines"`
	Refs        int            `json:"refs"`
	Truncated   bool           `json:"truncated"`
	Frames      []BrowserFrame `json:"frames,omitempty"`
	SHA256      string         `json:"sha256"`
}

type BrowserFindSummary struct {
	Generation    int      `json:"generation"`
	SnapshotTaken bool     `json:"snapshot_taken"`
	Total         int      `json:"total"`
	Refs          []string `json:"refs"`
}

type BrowserTextSummary struct {
	Source    string `json:"source"`
	Bytes     int    `json:"bytes"`
	SHA256    string `json:"sha256"`
	Truncated bool   `json:"truncated"`
}

type BrowserScreenshot struct {
	MediaType string       `json:"media_type"`
	Bytes     int          `json:"bytes"`
	Width     int          `json:"width"`
	Height    int          `json:"height"`
	SHA256    string       `json:"sha256"`
	Kind      string       `json:"kind"`
	Ref       string       `json:"ref,omitempty"`
	Clip      *BrowserRect `json:"clip,omitempty"`
	Scale     float64      `json:"scale"`
	View      BrowserView  `json:"view"`
	URL       string       `json:"url"`
	Title     string       `json:"title,omitempty"`
	Truncated bool         `json:"truncated"`
	TakenAt   time.Time    `json:"taken_at"`
	Image     ImageRef     `json:"image"`
}

type BrowserWaitSummary struct {
	Condition string `json:"condition"`
	Value     string `json:"value,omitempty"`
	Met       bool   `json:"met"`
	ElapsedMS int64  `json:"elapsed_ms"`
	LimitMS   int64  `json:"limit_ms"`
	URL       string `json:"url,omitempty"`
}

type BrowserActSummary struct {
	Action     string `json:"action"`
	Ref        string `json:"ref,omitempty"`
	Detail     string `json:"detail"`
	Settled    bool   `json:"settled"`
	Navigated  bool   `json:"navigated"`
	Generation int    `json:"generation"`
	Refs       int    `json:"refs"`
	SHA256     string `json:"sha256"`
}

type BrowserConsoleSummary struct {
	Since    int    `json:"since"`
	Mark     int    `json:"mark"`
	Total    int    `json:"total"`
	Shown    int    `json:"shown"`
	Errors   int    `json:"errors"`
	Warnings int    `json:"warnings"`
	Lost     int    `json:"lost"`
	SHA256   string `json:"sha256"`
}

type BrowserBaselineSummary struct {
	Name           string    `json:"name"`
	Status         string    `json:"status"`
	Saved          bool      `json:"saved"`
	DiffRatio      float64   `json:"diff_ratio"`
	DiffPixels     int       `json:"diff_pixels"`
	Pixels         int       `json:"pixels"`
	Regions        int       `json:"regions"`
	BaselineSHA256 string    `json:"baseline_sha256"`
	CaptureSHA256  string    `json:"capture_sha256"`
	Diff           *ImageRef `json:"diff,omitempty"`
}

type BrowserTarget struct {
	Role string `json:"role"`
	Name string `json:"name"`
}

type BrowserCheckItem struct {
	Kind     string         `json:"kind"`
	Ref      string         `json:"ref,omitempty"`
	Target   *BrowserTarget `json:"target,omitempty"`
	OtherRef string         `json:"other_ref,omitempty"`
	Other    *BrowserTarget `json:"other,omitempty"`
}

type BrowserCheckSummary struct {
	Checked int                `json:"checked"`
	Totals  map[string]int     `json:"totals"`
	Pass    bool               `json:"pass"`
	SHA256  string             `json:"sha256"`
	Items   []BrowserCheckItem `json:"items,omitempty"`
}

type BrowserMotionSummary struct {
	Frames     []string `json:"frames"`
	IntervalMS int64    `json:"interval_ms"`
	Moving     bool     `json:"moving"`
	Distinct   int      `json:"distinct_frames"`
	Sheet      ImageRef `json:"sheet"`
}

type BrowserAction struct {
	ToolCallID  string                  `json:"tool_call_id"`
	Caller      string                  `json:"caller"`
	Action      string                  `json:"action"`
	Arguments   json.RawMessage         `json:"arguments"`
	URL         string                  `json:"url,omitempty"`
	Path        string                  `json:"path,omitempty"`
	InputSHA256 string                  `json:"input_sha256,omitempty"`
	Target      *BrowserTarget          `json:"target,omitempty"`
	CoveredBy   *BrowserTarget          `json:"covered_by,omitempty"`
	Server      *BrowserDevServer       `json:"server,omitempty"`
	Page        *BrowserPage            `json:"page,omitempty"`
	Snapshot    *BrowserSnapshotSummary `json:"snapshot,omitempty"`
	Find        *BrowserFindSummary     `json:"find,omitempty"`
	Text        *BrowserTextSummary     `json:"text,omitempty"`
	Screenshot  *BrowserScreenshot      `json:"screenshot,omitempty"`
	Wait        *BrowserWaitSummary     `json:"wait,omitempty"`
	Act         *BrowserActSummary      `json:"act,omitempty"`
	Console     *BrowserConsoleSummary  `json:"console,omitempty"`
	Baseline    *BrowserBaselineSummary `json:"baseline,omitempty"`
	Layout      *BrowserCheckSummary    `json:"layout,omitempty"`
	Contrast    *BrowserCheckSummary    `json:"contrast,omitempty"`
	Motion      *BrowserMotionSummary   `json:"motion,omitempty"`
	Error       string                  `json:"error,omitempty"`
	At          time.Time               `json:"at"`
	ElapsedMS   int64                   `json:"elapsed_ms"`
	raw         json.RawMessage
}

func (a BrowserAction) MarshalJSON() ([]byte, error) {
	if len(a.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original browser action", ErrProtocol)
	}
	return a.raw, nil
}

var browserActionName = regexp.MustCompile(`^[a-z][a-z_]{0,31}$`)

func DecodeBrowserAction(event Event) (BrowserAction, error) {
	var body struct {
		Action json.RawMessage `json:"browser_action"`
	}
	var action BrowserAction
	if event.Kind != "browser_action" || json.Unmarshal(event.raw, &body) != nil || len(body.Action) == 0 ||
		json.Unmarshal(body.Action, &action) != nil {
		return BrowserAction{}, fmt.Errorf("%w: missing browser action", ErrProtocol)
	}
	action.raw = append(json.RawMessage(nil), body.Action...)
	if strings.TrimSpace(action.ToolCallID) == "" || action.Caller == "" || action.At.IsZero() ||
		action.ElapsedMS < 0 || !browserActionName.MatchString(action.Action) {
		return BrowserAction{}, fmt.Errorf("%w: browser action lacks its call, caller, action or time", ErrProtocol)
	}
	summaries := map[string]bool{
		"open": action.Page != nil, "snapshot": action.Snapshot != nil, "find": action.Find != nil,
		"text": action.Text != nil, "screenshot": action.Screenshot != nil, "wait": action.Wait != nil,
		"act": action.Act != nil, "console": action.Console != nil, "baseline": action.Baseline != nil,
		"layout": action.Layout != nil, "contrast": action.Contrast != nil, "motion": action.Motion != nil,
	}
	for name, present := range summaries {
		if present && name != action.Action {
			return BrowserAction{}, fmt.Errorf("%w: browser %s action carries a %s summary", ErrProtocol, action.Action, name)
		}
	}
	if present, known := summaries[action.Action]; known && !present && action.Error == "" {
		return BrowserAction{}, fmt.Errorf("%w: browser %s action lacks its summary", ErrProtocol, action.Action)
	}
	if action.Server != nil && action.Action != "open" {
		return BrowserAction{}, fmt.Errorf("%w: only an open records a dev server", ErrProtocol)
	}
	if shot := action.Screenshot; shot != nil {
		image := shot.Image
		if image.Validate() != nil || shot.MediaType != image.MediaType || shot.Bytes != image.Bytes ||
			shot.Width != image.Width || shot.Height != image.Height || !GoalDigest(shot.SHA256) {
			return BrowserAction{}, fmt.Errorf("%w: screenshot receipt differs from its stored image", ErrProtocol)
		}
	}
	if b := action.Baseline; b != nil && b.Diff != nil && b.Diff.Validate() != nil {
		return BrowserAction{}, fmt.Errorf("%w: invalid baseline diff image", ErrProtocol)
	}
	if m := action.Motion; m != nil && m.Sheet.Validate() != nil {
		return BrowserAction{}, fmt.Errorf("%w: invalid motion contact sheet", ErrProtocol)
	}
	return action, nil
}

func (a BrowserAction) Images() []ImageRef {
	var refs []ImageRef
	if a.Screenshot != nil {
		refs = append(refs, a.Screenshot.Image)
	}
	if a.Baseline != nil && a.Baseline.Diff != nil {
		refs = append(refs, *a.Baseline.Diff)
	}
	if a.Motion != nil {
		refs = append(refs, a.Motion.Sheet)
	}
	return refs
}

func (a BrowserAction) Summary() string {
	if a.Error != "" {
		return a.Action + " failed: " + a.Error
	}
	parts := []string{a.Action}
	switch {
	case a.Page != nil:
		parts = append(parts, a.Page.Mode, firstNonEmpty(a.Page.URL, a.Page.RequestedURL, a.Path),
			a.Page.View.Size, a.Page.View.Theme)
		if a.Server != nil {
			parts = append(parts, fmt.Sprintf("dev server pid %d", a.Server.PID))
		}
		if a.Page.Blocked > 0 {
			parts = append(parts, fmt.Sprintf("%d blocked", a.Page.Blocked))
		}
	case a.Snapshot != nil:
		parts = append(parts, fmt.Sprintf("%d lines", a.Snapshot.Lines), fmt.Sprintf("%d refs", a.Snapshot.Refs))
		if a.Snapshot.Truncated {
			parts = append(parts, "truncated")
		}
	case a.Find != nil:
		parts = append(parts, fmt.Sprintf("%d matches", a.Find.Total))
	case a.Text != nil:
		parts = append(parts, a.Text.Source, fmt.Sprintf("%d bytes", a.Text.Bytes))
		if a.Text.Truncated {
			parts = append(parts, "truncated")
		}
	case a.Screenshot != nil:
		s := a.Screenshot
		if s.Kind != "viewport" {
			parts = append(parts, s.Kind)
		}
		parts = append(parts, s.View.Size, s.View.Theme, fmt.Sprintf("%dx%d", s.Width, s.Height))
		if s.Scale > 1 {
			parts = append(parts, fmt.Sprintf("x%g", s.Scale))
		}
		if s.Truncated {
			parts = append(parts, "truncated")
		}
	case a.Wait != nil:
		met := "met"
		if !a.Wait.Met {
			met = "not met"
		}
		parts = append(parts, a.Wait.Condition, met, fmt.Sprintf("%d ms", a.Wait.ElapsedMS))
	case a.Act != nil:
		parts = append(parts, a.Act.Action, a.Act.Ref)
		if a.Act.Navigated {
			parts = append(parts, "navigated")
		}
	case a.Console != nil:
		parts = append(parts, fmt.Sprintf("%d errors", a.Console.Errors), fmt.Sprintf("%d warnings", a.Console.Warnings))
	case a.Baseline != nil:
		parts = append(parts, a.Baseline.Name, a.Baseline.Status)
		if a.Baseline.Status == "changed" {
			parts = append(parts, fmt.Sprintf("%.2f%% differs", a.Baseline.DiffRatio*100))
		}
	case a.Layout != nil:
		parts = append(parts, checkWord(a.Layout.Pass), fmt.Sprintf("%d checked", a.Layout.Checked))
	case a.Contrast != nil:
		parts = append(parts, checkWord(a.Contrast.Pass), fmt.Sprintf("%d checked", a.Contrast.Checked))
	case a.Motion != nil:
		moving := "still"
		if a.Motion.Moving {
			moving = "moving"
		}
		parts = append(parts, moving, fmt.Sprintf("%d frames", len(a.Motion.Frames)))
	}
	kept := parts[:0]
	for _, part := range parts {
		if part != "" {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, " · ")
}

func checkWord(pass bool) string {
	if pass {
		return "pass"
	}
	return "fail"
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
