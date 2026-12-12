package protocol

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

var ErrBrowserProfileExcluded = errors.New("logged-in profile browsing is excluded from Biv research by owner policy")

const (
	PlanBrowserReads = 8
	WorkBrowserReads = 16
)

type BrowserPolicy struct {
	Caller   string   `json:"caller"`
	Modes    []string `json:"modes"`
	Profile  string   `json:"profile,omitempty"`
	MaxReads int      `json:"max_reads"`
	Priority string   `json:"priority"`
}

func (p BrowserPolicy) Validate() error {
	if len(p.Caller) < 1 || len(p.Caller) > 80 || p.MaxReads < 1 || p.MaxReads > 16 ||
		p.Priority != "interactive" && p.Priority != "background" || len(p.Modes) < 1 || len(p.Modes) > 4 {
		return fmt.Errorf("%w: browser selection requires caller, modes, max_reads 1..16 and interactive/background priority", ErrInvalid)
	}
	seen := make(map[string]bool)
	for _, mode := range p.Modes {
		if mode != "search" && mode != "fresh" && mode != "profile" && mode != "local" && mode != "dev" || seen[mode] {
			return fmt.Errorf("%w: browser modes must be unique search, fresh, profile, local or dev", ErrInvalid)
		}
		seen[mode] = true
	}
	if seen["profile"] != (p.Profile != "") || p.Profile != "" && !regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`).MatchString(p.Profile) {
		return fmt.Errorf("%w: profile mode requires one configured profile name", ErrInvalid)
	}
	return nil
}

func (p *BrowserPolicy) Allows(mode string) bool {
	return p != nil && slices.Contains(p.Modes, mode)
}

func DefaultBrowser(mode string, allowExec bool) *BrowserPolicy {
	switch mode {
	case "plan":
		return &BrowserPolicy{Caller: "plan", Modes: []string{"search", "fresh"}, MaxReads: PlanBrowserReads, Priority: "interactive"}
	case "work":
		modes := []string{"search", "fresh", "local"}
		if allowExec {
			modes = append(modes, "dev")
		}
		return &BrowserPolicy{Caller: "work", Modes: modes, MaxReads: WorkBrowserReads, Priority: "interactive"}
	}
	return nil
}

const browserReadInstructions = " To read a web page, call browser_snapshot first, then browser_find and the refs it returns, and browser_text for the main text. " +
	"Take a browser_screenshot only for what the tree cannot show: canvas, text inside images or overlapping layers. " +
	"A ref is valid only on the snapshot that issued it; after a stale-ref error, take a new snapshot. " +
	"Wait with browser_wait conditions, never with retries. " +
	"Biv browses public pages in a fresh profile only; never ask for logged-in browsing."

const browserWorkInstructions = " When the work has a visual surface, such as web pages or a UI, look at the result in the browser before reporting it done. " +
	"Open static HTML by its workspace path with browser_open. " +
	"Capture browser_screenshot at desktop and mobile size, each in light and dark theme, and zoom small text with kind region and a scale."

const browserDevInstructions = " For an app with a dev server, start it with process_start, wait until its output shows it is ready, then browser_open its http://127.0.0.1 or localhost URL. " +
	"Interact by snapshot, then browser_act on a ref, then read the new snapshot it returns. " +
	"Judge layout with browser_layout and text contrast with browser_contrast. " +
	"Use browser_baseline to catch regressions (the first capture under a name saves the baseline) and browser_motion for animation. " +
	"Check browser_console at the end."

const browserReportInstructions = " Report which pages, sizes, themes and checks you looked at, and what you could not check."

func BrowserInstructions(mode string, allowExec bool, browser *BrowserPolicy) string {
	if !browser.Allows("fresh") && !browser.Allows("local") && !browser.Allows("dev") {
		return ""
	}
	text := browserReadInstructions
	if mode != "work" || !browser.Allows("local") && !browser.Allows("dev") {
		return text
	}
	text += browserWorkInstructions
	if allowExec && browser.Allows("dev") {
		text += browserDevInstructions
	}
	return text + browserReportInstructions
}

func ApplyBrowserDefaults(r *Request) {
	if r.Browser == nil {
		r.Browser = DefaultBrowser(r.Mode, r.AllowExec)
	}
	r.Instructions += BrowserInstructions(r.Mode, r.AllowExec, r.Browser)
}

type BrowserLink struct {
	Text string `json:"text"`
	URL  string `json:"url"`
}

type BrowserLayout struct {
	Width              int  `json:"width"`
	Height             int  `json:"height"`
	DocumentWidth      int  `json:"document_width"`
	DocumentHeight     int  `json:"document_height"`
	HorizontalOverflow bool `json:"horizontal_overflow"`
	TextRects          []struct {
		Text   string  `json:"text"`
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Width  float64 `json:"width"`
		Height float64 `json:"height"`
	} `json:"text_rects"`
}

type BrowserResult struct {
	RequestedURL string         `json:"requested_url"`
	FinalURL     string         `json:"final_url,omitempty"`
	Mode         string         `json:"mode"`
	Profile      string         `json:"profile,omitempty"`
	FetchedAt    time.Time      `json:"fetched_at"`
	Title        string         `json:"title,omitempty"`
	Text         string         `json:"text"`
	Links        []BrowserLink  `json:"links,omitempty"`
	SHA256       string         `json:"sha256"`
	Complete     bool           `json:"complete"`
	Truncated    bool           `json:"truncated"`
	Settled      bool           `json:"settled"`
	Blocked      int            `json:"blocked_requests"`
	Layout       *BrowserLayout `json:"layout,omitempty"`
}

type BrowserRead struct {
	ToolCallID  string        `json:"tool_call_id"`
	Caller      string        `json:"caller"`
	Operation   string        `json:"operation"`
	Query       string        `json:"query,omitempty"`
	Path        string        `json:"path,omitempty"`
	InputSHA256 string        `json:"input_sha256,omitempty"`
	Result      BrowserResult `json:"result"`
	Error       string        `json:"error,omitempty"`
}

func DecodeBrowserRead(event Event) (BrowserRead, error) {
	var body struct {
		Read *BrowserRead `json:"browser_read"`
	}
	if json.Unmarshal(event.raw, &body) != nil || event.Kind != "browser_read" || body.Read == nil {
		return BrowserRead{}, fmt.Errorf("%w: missing browser observation", ErrProtocol)
	}
	read := *body.Read
	result := read.Result
	if strings.TrimSpace(read.ToolCallID) == "" || read.Caller == "" || result.FetchedAt.IsZero() ||
		read.Operation != "read" && read.Operation != "search" && read.Operation != "observe" ||
		read.Operation == "search" && (read.Query == "" || result.Mode != "fresh") ||
		result.Mode != "fresh" && result.Mode != "profile" && result.Mode != "local" ||
		(read.Operation == "observe") != (result.Mode == "local") ||
		read.Operation == "observe" && (read.Path == "" || !GoalDigest(read.InputSHA256)) ||
		(result.Mode == "profile") != (result.Profile != "") ||
		len(result.Text) > 256<<10 || !utf8.ValidString(result.Text) || result.Blocked < 0 ||
		fmt.Sprintf("%x", sha256.Sum256([]byte(result.Text))) != result.SHA256 ||
		result.Complete && (result.Truncated || !result.Settled || result.Blocked != 0 || read.Error != "" || result.FinalURL == "") {
		return BrowserRead{}, fmt.Errorf("%w: inconsistent browser observation", ErrProtocol)
	}
	if layout := result.Layout; layout != nil {
		if result.Mode != "local" || layout.Width < 1 || layout.Width > 4096 ||
			layout.Height < 1 || layout.Height > 4096 || layout.DocumentWidth < 0 ||
			layout.DocumentHeight < 0 || layout.HorizontalOverflow != (layout.DocumentWidth > layout.Width) ||
			len(layout.TextRects) > 256 {
			return BrowserRead{}, fmt.Errorf("%w: inconsistent local layout observation", ErrProtocol)
		}
	} else if result.Mode == "local" && result.Complete {
		return BrowserRead{}, fmt.Errorf("%w: complete local observation lacks layout", ErrProtocol)
	}
	return read, nil
}
