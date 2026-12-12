package browser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

const DefaultTolerance = 8

const (
	motionFramesMax = 12
	motionWindowMax = 10 * time.Second
)

var baselineName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

type BaselineRequest struct {
	Name      string
	Shot      ShotRequest
	Tolerance int
	MaxRatio  float64
	Update    bool
}

type BaselineImage struct {
	SHA256  string    `json:"sha256"`
	Width   int       `json:"width"`
	Height  int       `json:"height"`
	Kind    string    `json:"kind"`
	View    View      `json:"view"`
	URL     string    `json:"url"`
	SavedAt time.Time `json:"saved_at"`
}

type BaselineResult struct {
	Name       string        `json:"name"`
	Status     string        `json:"status"`
	Saved      bool          `json:"saved"`
	Message    string        `json:"message"`
	DiffRatio  float64       `json:"diff_ratio"`
	DiffPixels int           `json:"diff_pixels"`
	Pixels     int           `json:"pixels"`
	Tolerance  int           `json:"tolerance"`
	MaxRatio   float64       `json:"max_ratio"`
	Regions    []Rect        `json:"regions,omitempty"`
	Baseline   BaselineImage `json:"baseline"`
	Capture    Shot          `json:"capture"`
	Diff       []byte        `json:"-"`
	DiffType   string        `json:"-"`
}

func (m *Manager) baselineDir(workspace string) string {
	sum := sha256.Sum256([]byte(workspace))
	return filepath.Join(m.root, "baselines", hex.EncodeToString(sum[:16]))
}

func (m *Manager) Baseline(ctx context.Context, workspace, runID string, request BaselineRequest) (result BaselineResult, err error) {
	if !baselineName.MatchString(request.Name) {
		return result, errors.New("a baseline name is 1..64 of a-z, 0-9, '.', '_' and '-', starting with a letter or digit")
	}
	if request.Tolerance < 0 || request.Tolerance > 255 || request.MaxRatio < 0 || request.MaxRatio > 1 {
		return result, errors.New("tolerance must be 0..255 and max_ratio 0..1")
	}
	shotRequest, err := request.Shot.normalized()
	if err != nil {
		return result, err
	}
	result.Name, result.Tolerance, result.MaxRatio = request.Name, request.Tolerance, request.MaxRatio
	err = m.action(ctx, workspace, runID, func(ctx context.Context, p *Page) error {
		if p.mode == "fresh" {
			return errors.New("visual checks read workspace pages: a dev server or a local file")
		}
		result.Capture, err = p.shoot(ctx, shotRequest, true)
		return err
	})
	if err != nil {
		return result, err
	}
	capture := result.Capture
	directory := m.baselineDir(workspace)
	imagePath, metaPath := filepath.Join(directory, request.Name+".png"), filepath.Join(directory, request.Name+".json")
	current := BaselineImage{SHA256: capture.SHA256, Width: capture.Width, Height: capture.Height, Kind: capture.Kind,
		View: capture.View, URL: capture.URL, SavedAt: time.Now().UTC()}
	save := func() error {
		if err := os.MkdirAll(directory, 0700); err != nil {
			return err
		}
		if err := writeAtomic(imagePath, capture.Data); err != nil {
			return err
		}
		result.Saved, result.Baseline = true, current
		return saveJSON(metaPath, current)
	}
	stored, err := os.ReadFile(imagePath)
	if errors.Is(err, os.ErrNotExist) {
		result.Status, result.Message = "saved", fmt.Sprintf("no baseline %q existed; this capture is now the baseline", request.Name)
		return result, save()
	}
	if err != nil {
		return result, err
	}
	meta, err := os.ReadFile(metaPath)
	if err != nil {
		return result, err
	}
	if err := json.Unmarshal(meta, &result.Baseline); err != nil {
		return result, fmt.Errorf("baseline %q is unreadable: %w", request.Name, err)
	}
	if sum := sha256.Sum256(stored); hex.EncodeToString(sum[:]) != result.Baseline.SHA256 {
		return result, fmt.Errorf("baseline %q does not match its record; save it again with update", request.Name)
	}
	if result.Baseline.View != capture.View || result.Baseline.Kind != capture.Kind {
		return result, fmt.Errorf("baseline %q is a %s capture at %s %s; capture the same kind, size and theme, or use another name",
			request.Name, result.Baseline.Kind, result.Baseline.View.Size, result.Baseline.View.Theme)
	}
	older, err := decodeNRGBA(stored)
	if err != nil {
		return result, err
	}
	newer, err := decodeNRGBA(capture.Data)
	if err != nil {
		return result, err
	}
	if older.Rect.Size() != newer.Rect.Size() {
		result.Status, result.DiffRatio = "size_changed", 1
		result.Pixels = newer.Rect.Dx() * newer.Rect.Dy()
		result.Message = fmt.Sprintf("the capture is %dx%d pixels, the baseline %dx%d", newer.Rect.Dx(), newer.Rect.Dy(), older.Rect.Dx(), older.Rect.Dy())
	} else {
		diff := diffPixels(older, newer, request.Tolerance, true)
		result.Pixels, result.DiffPixels = diff.Pixels, diff.Changed
		result.DiffRatio = float64(diff.Changed) / float64(diff.Pixels)
		result.Regions = cssRects(diff.Regions, capture.View.Scale*capture.Scale)
		result.Status = "same"
		if result.DiffRatio > request.MaxRatio {
			result.Status = "changed"
		}
		result.Message = fmt.Sprintf("%d of %d pixels differ by more than %d", diff.Changed, diff.Pixels, request.Tolerance)
		if diff.Changed > 0 {
			if result.Diff, result.DiffType, err = encodeImage(diff.Image); err != nil {
				return result, err
			}
		}
	}
	if request.Update && result.Status != "same" {
		return result, save()
	}
	return result, nil
}

func writeAtomic(path string, data []byte) (err error) {
	file, err := os.CreateTemp(filepath.Dir(path), ".baseline-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(file.Name()))
		}
	}()
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

type LayoutIssue struct {
	Kind        string  `json:"kind"`
	Element     string  `json:"element"`
	Ref         string  `json:"ref,omitempty"`
	Other       string  `json:"other,omitempty"`
	OtherRef    string  `json:"other_ref,omitempty"`
	Box         Rect    `json:"box"`
	OtherBox    *Rect   `json:"other_box,omitempty"`
	Amount      float64 `json:"amount"`
	Detail      string  `json:"detail"`
	Index       int     `json:"index"`
	OtherIdx    int     `json:"other_index"`
	Target      *Target `json:"-"`
	OtherTarget *Target `json:"-"`
}

type LayoutReport struct {
	URL                string         `json:"url"`
	View               View           `json:"view"`
	Refs               []string       `json:"refs,omitempty"`
	DocumentWidth      float64        `json:"document_width"`
	HorizontalOverflow bool           `json:"horizontal_overflow"`
	Checked            int            `json:"checked"`
	Overlaps           []LayoutIssue  `json:"overlaps"`
	Clipped            []LayoutIssue  `json:"clipped"`
	Overflowing        []LayoutIssue  `json:"overflowing"`
	Totals             map[string]int `json:"totals"`
	Truncated          bool           `json:"truncated"`
	Pass               bool           `json:"pass"`
}

func (m *Manager) Layout(ctx context.Context, workspace, runID string, refs []string) (report LayoutReport, err error) {
	if len(refs) > 50 {
		return report, errors.New("layout checks take at most 50 refs")
	}
	err = m.action(ctx, workspace, runID, func(ctx context.Context, p *Page) error {
		if p.mode == "fresh" {
			return errors.New("visual checks read workspace pages: a dev server or a local file")
		}
		var raw struct {
			DocumentWidth float64        `json:"documentWidth"`
			Horizontal    bool           `json:"horizontal"`
			Checked       int            `json:"checked"`
			Truncated     bool           `json:"truncated"`
			Overlaps      []LayoutIssue  `json:"overlaps"`
			Clipped       []LayoutIssue  `json:"clipped"`
			Overflowing   []LayoutIssue  `json:"overflowing"`
			Totals        map[string]int `json:"totals"`
		}
		if err := p.callOn(ctx, layoutCheck, nil, refs, &raw); err != nil {
			return err
		}
		name := func(i int) string {
			if i >= 0 && i < len(refs) {
				return refs[i]
			}
			return ""
		}
		for _, list := range [][]LayoutIssue{raw.Overlaps, raw.Clipped, raw.Overflowing} {
			for i := range list {
				list[i].Ref, list[i].OtherRef = name(list[i].Index), name(list[i].OtherIdx)
				list[i].Target, list[i].OtherTarget = p.snap.target(list[i].Ref), p.snap.target(list[i].OtherRef)
			}
		}
		where, err := p.location(ctx)
		if err != nil {
			return err
		}
		report = LayoutReport{URL: where.URL, View: p.view, Refs: refs, DocumentWidth: raw.DocumentWidth,
			HorizontalOverflow: raw.Horizontal, Checked: raw.Checked, Overlaps: raw.Overlaps, Clipped: raw.Clipped,
			Overflowing: raw.Overflowing, Totals: raw.Totals, Truncated: raw.Truncated}
		report.Pass = raw.Totals["overlaps"]+raw.Totals["clipped"]+raw.Totals["overflowing"] == 0 && !raw.Horizontal
		return nil
	})
	return report, err
}

type ContrastFinding struct {
	Element    string  `json:"element"`
	Ref        string  `json:"ref,omitempty"`
	Index      int     `json:"index"`
	Text       string  `json:"text"`
	Ratio      float64 `json:"ratio,omitempty"`
	Required   float64 `json:"required"`
	Color      string  `json:"color,omitempty"`
	Background string  `json:"background,omitempty"`
	FontSize   float64 `json:"font_size"`
	Bold       bool    `json:"bold"`
	Large      bool    `json:"large"`
	Box        Rect    `json:"box"`
	Detail     string  `json:"detail,omitempty"`
	Target     *Target `json:"-"`
}

type ContrastReport struct {
	URL          string            `json:"url"`
	View         View              `json:"view"`
	Refs         []string          `json:"refs,omitempty"`
	Checked      int               `json:"checked"`
	Failing      []ContrastFinding `json:"failing"`
	Undetermined []ContrastFinding `json:"undetermined"`
	Totals       map[string]int    `json:"totals"`
	Truncated    bool              `json:"truncated"`
	Pass         bool              `json:"pass"`
}

func (m *Manager) Contrast(ctx context.Context, workspace, runID string, refs []string) (report ContrastReport, err error) {
	if len(refs) > 50 {
		return report, errors.New("contrast checks take at most 50 refs")
	}
	err = m.action(ctx, workspace, runID, func(ctx context.Context, p *Page) error {
		if p.mode == "fresh" {
			return errors.New("visual checks read workspace pages: a dev server or a local file")
		}
		var raw struct {
			Checked      int               `json:"checked"`
			Truncated    bool              `json:"truncated"`
			Failing      []ContrastFinding `json:"failing"`
			Undetermined []ContrastFinding `json:"undetermined"`
			Totals       map[string]int    `json:"totals"`
		}
		if err := p.callOn(ctx, contrastCheck, nil, refs, &raw); err != nil {
			return err
		}
		for _, list := range [][]ContrastFinding{raw.Failing, raw.Undetermined} {
			for i := range list {
				if list[i].Index >= 0 && list[i].Index < len(refs) {
					list[i].Ref = refs[list[i].Index]
					list[i].Target = p.snap.target(list[i].Ref)
				}
			}
		}
		where, err := p.location(ctx)
		if err != nil {
			return err
		}
		report = ContrastReport{URL: where.URL, View: p.view, Refs: refs, Checked: raw.Checked, Failing: raw.Failing,
			Undetermined: raw.Undetermined, Totals: raw.Totals, Truncated: raw.Truncated, Pass: raw.Totals["failing"] == 0}
		return nil
	})
	return report, err
}

type MotionRequest struct {
	Shot      ShotRequest
	Frames    int
	Interval  time.Duration
	Tolerance int
}

type MotionFrame struct {
	Index   int     `json:"index"`
	AtMS    int64   `json:"at_ms"`
	SHA256  string  `json:"sha256"`
	Changed float64 `json:"changed_from_previous"`
	Regions []Rect  `json:"regions,omitempty"`
}

type MotionResult struct {
	URL         string        `json:"url"`
	View        View          `json:"view"`
	Kind        string        `json:"kind"`
	Clip        *Rect         `json:"clip,omitempty"`
	IntervalMS  int64         `json:"interval_ms"`
	Tolerance   int           `json:"tolerance"`
	Frames      []MotionFrame `json:"frames"`
	Moving      bool          `json:"moving"`
	Distinct    int           `json:"distinct_frames"`
	ChangedArea *Rect         `json:"changed_area,omitempty"`
	Columns     int           `json:"sheet_columns"`
	Sheet       []byte        `json:"-"`
	SheetType   string        `json:"-"`
}

func (m *Manager) Motion(ctx context.Context, workspace, runID string, request MotionRequest) (result MotionResult, err error) {
	if request.Frames == 0 {
		request.Frames = 6
	}
	if request.Interval == 0 {
		request.Interval = 250 * time.Millisecond
	}
	if request.Frames < 2 || request.Frames > motionFramesMax || request.Interval < 50*time.Millisecond ||
		request.Interval > 2*time.Second || time.Duration(request.Frames-1)*request.Interval > motionWindowMax ||
		request.Tolerance < 0 || request.Tolerance > 255 {
		return result, errors.New("motion takes frames 2..12, interval_ms 50..2000 within a 10 s window, and tolerance 0..255")
	}
	shotRequest, err := request.Shot.normalized()
	if err != nil {
		return result, err
	}
	result.Kind, result.IntervalMS, result.Tolerance = shotRequest.Kind, request.Interval.Milliseconds(), request.Tolerance
	err = m.action(ctx, workspace, runID, func(ctx context.Context, p *Page) error {
		if p.mode == "fresh" {
			return errors.New("visual checks read workspace pages: a dev server or a local file")
		}
		if err := p.conn.call(ctx, p.session, "Page.bringToFront", map[string]any{}, nil); err != nil {
			return err
		}
		var frames []*image.NRGBA
		var changed [][]image.Rectangle
		var previous *image.NRGBA
		var union image.Rectangle
		distinct := map[string]bool{}
		start := time.Now()
		for i := range request.Frames {
			if i > 0 {
				timer := time.NewTimer(time.Until(start.Add(time.Duration(i) * request.Interval)))
				select {
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				case <-timer.C:
				}
			}
			shot, err := p.shoot(ctx, shotRequest, true)
			if err != nil {
				return err
			}
			frame := MotionFrame{Index: i, AtMS: time.Since(start).Milliseconds(), SHA256: shot.SHA256}
			current, err := decodeNRGBA(shot.Data)
			if err != nil {
				return err
			}
			var regions []image.Rectangle
			if previous != nil {
				if previous.Rect.Size() != current.Rect.Size() {
					return errors.New("the capture changed size between frames; capture a fixed region or the viewport")
				}
				diff := diffPixels(previous, current, request.Tolerance, false)
				frame.Changed = float64(diff.Changed) / float64(diff.Pixels)
				regions = diff.Regions
				frame.Regions = cssRects(regions, shot.View.Scale*shot.Scale)
				for _, r := range regions {
					union = union.Union(r)
				}
			}
			result.URL, result.View, result.Clip = shot.URL, shot.View, shot.Clip
			distinct[shot.SHA256] = true
			result.Frames = append(result.Frames, frame)
			frames, changed, previous = append(frames, current), append(changed, regions), current
		}
		result.Distinct, result.Moving = len(distinct), !union.Empty()
		if result.Moving {
			area := cssRects([]image.Rectangle{union}, result.View.Scale*shotRequest.Scale)[0]
			result.ChangedArea = &area
		}
		sheet, columns := contactSheet(frames, changed)
		result.Columns = columns
		result.Sheet, result.SheetType, err = encodeImage(sheet)
		return err
	})
	return result, err
}

const layoutCheck = `function(options, ...targets) {
` + jsLabel + `
const maxIssues = 30, limit = 5000;
const vw = document.documentElement.clientWidth;
const box = r => ({x: r.left + scrollX, y: r.top + scrollY, width: r.width, height: r.height});
const skip = ["SCRIPT", "STYLE", "NOSCRIPT", "TEMPLATE", "HEAD", "META", "LINK", "TITLE", "BR", "WBR"];
const shown = e => {
  const s = getComputedStyle(e);
  if (s.display === "none" || s.display === "contents" || s.visibility !== "visible" || parseFloat(s.opacity) === 0) return false;
  const r = e.getBoundingClientRect();
  return r.width > 0 && r.height > 0;
};
const byRef = targets.length > 0;
let all = byRef ? targets : Array.from(document.body ? document.body.querySelectorAll("*") : []);
const truncated = all.length > limit;
all = all.slice(0, limit).filter(e => !skip.includes(e.tagName) && shown(e));
const index = new Map(targets.map((e, i) => [e, i]));
const at = e => index.has(e) ? index.get(e) : -1;
const out = {checked: all.length, truncated, overlaps: [], clipped: [], overflowing: [],
  totals: {overlaps: 0, clipped: 0, overflowing: 0}};
const push = (kind, issue) => { out.totals[kind]++; if (out[kind].length < maxIssues) out[kind].push(issue); };
const layered = e => { const p = getComputedStyle(e).position; return p === "fixed" || p === "sticky"; };
const groups = new Map();
if (byRef) groups.set(null, all);
else for (const e of all) { const g = groups.get(e.parentElement) || []; g.push(e); groups.set(e.parentElement, g); }
for (const group of groups.values()) {
  const items = group.filter(e => getComputedStyle(e).display !== "inline" && (byRef || !layered(e))).slice(0, 200);
  const rects = items.map(e => e.getBoundingClientRect());
  for (let i = 0; i < items.length; i++) for (let j = i + 1; j < items.length; j++) {
    if (items[i].contains(items[j]) || items[j].contains(items[i])) continue;
    const a = rects[i], b = rects[j];
    const w = Math.min(a.right, b.right) - Math.max(a.left, b.left), h = Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top);
    if (w > 1 && h > 1) push("overlaps", {kind: "overlap", element: label(items[i]), index: at(items[i]),
      other: label(items[j]), other_index: at(items[j]), box: box(a), other_box: box(b), amount: Math.round(w * h),
      detail: "boxes overlap by " + Math.round(w) + "x" + Math.round(h) + " px"});
  }
}
for (const e of all) {
  const s = getComputedStyle(e);
  const clipsX = s.overflowX === "hidden" || s.overflowX === "clip", clipsY = s.overflowY === "hidden" || s.overflowY === "clip";
  const dx = e.scrollWidth - e.clientWidth, dy = e.scrollHeight - e.clientHeight;
  const hidden = [];
  if (clipsX && dx > 1) hidden.push(dx + " px of " + e.scrollWidth + " px wide content");
  if (clipsY && dy > 1) hidden.push(dy + " px of " + e.scrollHeight + " px tall content");
  if (hidden.length) push("clipped", {kind: "clipped", element: label(e), index: at(e), other_index: -1,
    box: box(e.getBoundingClientRect()), amount: Math.max(clipsX ? dx : 0, clipsY ? dy : 0),
    detail: "overflow " + s.overflowX + "/" + s.overflowY + " hides " + hidden.join(" and ") +
      (s.textOverflow === "ellipsis" ? " (text-overflow: ellipsis)" : "")});
}
out.documentWidth = document.documentElement.scrollWidth;
out.horizontal = out.documentWidth > vw + 1;
const right = e => e.getBoundingClientRect().right + scrollX;
const contained = e => {
  for (let a = e.parentElement; a && a !== document.body && a !== document.documentElement; a = a.parentElement)
    if (getComputedStyle(a).overflowX !== "visible") return true;
  return false;
};
if (out.horizontal || byRef) for (const e of all) {
  if (right(e) <= vw + 1 || contained(e)) continue;
  const parent = e.parentElement;
  if (!byRef && parent && parent !== document.body && shown(parent) && right(parent) > vw + 1) continue;
  push("overflowing", {kind: "overflow", element: label(e), index: at(e), other_index: -1, box: box(e.getBoundingClientRect()),
    amount: Math.round(right(e) - vw), detail: "right edge at " + Math.round(right(e)) + " px, past the " + vw + " px viewport"});
}
return out;
}`

const contrastCheck = `function(options, ...targets) {
` + jsLabel + `
const limit = 5000, maxIssues = 50;
const canvas = document.createElement("canvas");
canvas.width = canvas.height = 1;
const g = canvas.getContext("2d", {willReadFrequently: true});
const parse = c => {
  const m = /^rgba?\(\s*([\d.]+)[\s,]+([\d.]+)[\s,]+([\d.]+)(?:\s*[,\/]\s*([\d.]+)(%?))?\s*\)$/.exec(c);
  if (m) return [+m[1], +m[2], +m[3], m[4] === undefined ? 1 : m[5] ? m[4] / 100 : +m[4]];
  g.clearRect(0, 0, 1, 1); g.fillStyle = "#000"; g.fillStyle = c; g.fillRect(0, 0, 1, 1);
  const d = g.getImageData(0, 0, 1, 1).data;
  return [d[0], d[1], d[2], d[3] / 255];
};
const over = (top, under) => { const a = top[3]; return [0, 1, 2].map(i => top[i] * a + under[i] * (1 - a)).concat(1); };
const channel = v => { v /= 255; return v <= 0.04045 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); };
const luminance = c => 0.2126 * channel(c[0]) + 0.7152 * channel(c[1]) + 0.0722 * channel(c[2]);
const hex = c => "#" + c.slice(0, 3).map(v => Math.round(v).toString(16).padStart(2, "0")).join("");
const behind = e => {
  const layers = [];
  let opacity = 1;
  for (let a = e; a; a = a.parentElement) {
    const s = getComputedStyle(a);
    opacity *= parseFloat(s.opacity);
    if (s.backgroundImage !== "none") return {image: true};
    const c = parse(s.backgroundColor);
    if (c[3] > 0) layers.push(c);
    if (c[3] >= 1) break;
  }
  let base = [255, 255, 255, 1];
  for (let i = layers.length - 1; i >= 0; i--) base = over(layers[i], base);
  return {color: base, opacity};
};
const byRef = targets.length > 0;
let all = byRef ? targets.flatMap(t => [t, ...t.querySelectorAll("*")]) : Array.from(document.body ? document.body.querySelectorAll("*") : []);
const truncated = all.length > limit;
all = all.slice(0, limit);
const index = new Map(targets.map((e, i) => [e, i]));
const out = {checked: 0, truncated, failing: [], undetermined: [], totals: {failing: 0, undetermined: 0}};
for (const e of all) {
  if (["SCRIPT", "STYLE", "NOSCRIPT", "TEMPLATE", "TITLE", "OPTION"].includes(e.tagName)) continue;
  const own = Array.from(e.childNodes).filter(n => n.nodeType === 3 && n.textContent.trim()).map(n => n.textContent.trim()).join(" ");
  if (!own) continue;
  const s = getComputedStyle(e);
  if (s.display === "none" || s.visibility !== "visible") continue;
  const r = e.getBoundingClientRect();
  if (r.width <= 1 || r.height <= 1 || e.closest(":disabled")) continue;
  out.checked++;
  const size = parseFloat(s.fontSize), bold = parseInt(s.fontWeight, 10) >= 700;
  const large = size >= 24 || size >= 18.66 && bold;
  const finding = {element: label(e), index: index.has(e) ? index.get(e) : -1, text: own.replace(/\s+/g, " ").slice(0, 60),
    required: large ? 3 : 4.5, font_size: size, bold, large,
    box: {x: r.left + scrollX, y: r.top + scrollY, width: r.width, height: r.height}};
  const bg = behind(e);
  if (bg.image) {
    out.totals.undetermined++;
    if (out.undetermined.length < 10) out.undetermined.push({...finding, detail: "text over a background image or gradient"});
    continue;
  }
  const fg = parse(s.color);
  const text = over([fg[0], fg[1], fg[2], fg[3] * bg.opacity], bg.color);
  const l1 = luminance(text), l2 = luminance(bg.color);
  const ratio = (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
  if (ratio < finding.required) {
    out.totals.failing++;
    if (out.failing.length < maxIssues) out.failing.push({...finding, ratio: Math.round(ratio * 100) / 100,
      color: hex(text), background: hex(bg.color)});
  }
}
return out;
}`
