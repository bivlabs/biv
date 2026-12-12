package present

import (
	"encoding/json"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func loopPhrase(name string) (phrase, bool) {
	switch name {
	case "write_file":
		return fileMade, true
	case "append_file", "edit_file":
		return fileEdited, true
	case "read_file":
		return fileOpened, true
	case "run_command":
		return programRan, true
	case "browser_open":
		return pageOpened, true
	case "browser_act":
		return pageUsed, true
	case "browser_screenshot", "browser_read", "browser_snapshot", "browser_layout", "browser_contrast",
		"browser_console", "browser_motion", "browser_baseline", "browser_style":
		return pageLooked, true
	case "computer_apps":
		return appsLooked, true
	case "computer_observe":
		return screenLooked, true
	case "computer_act":
		return screenUsed, true
	case "look_at_video":
		return videoLooked, true
	case renameTool:
		return renameRunning, true
	}
	if strings.HasPrefix(name, "mcp__") {
		return outsideUsed, true
	}
	return 0, false
}

func computerDrag(call provider.ToolCall) bool {
	var args struct{ Action string }
	return call.Name == "computer_act" && json.Unmarshal(call.Arguments, &args) == nil && args.Action == "drag"
}

func checkPhrase(k phrase) phrase {
	switch k {
	case programRan:
		return worksChecked
	case fileOpened:
		return fileChecked
	}
	return k
}

func (p *Run) stepWords(k phrase, d *protocol.ItemDetail) protocol.Display {
	object := ""
	switch {
	case d.Tool == "run_command":
		object, _, _ = strings.Cut(d.Command, " ")
		object = strings.Trim(object, `"`)
	case strings.HasPrefix(d.Tool, "mcp__"):
		object, _, _ = strings.Cut(strings.TrimPrefix(d.Tool, "mcp__"), "__")
	case len(d.Paths) > 0:
		object = d.Paths[0]
	}
	return objectWords(p.words[k], object)
}

func objectWords(w protocol.Display, object string) protocol.Display {
	if object == "" {
		if strings.Contains(w.Doing, "#1") {
			w.Doing, w.Done = w.Title, w.Title
		}
		return w
	}
	object = clipCells(path.Base(object), 24)
	w.Doing = strings.Replace(w.Doing, "#1", object, 1)
	w.Done = strings.Replace(w.Done, "#1", object, 1)
	return w
}

func clipCells(s string, limit int) string {
	total := 0
	for _, r := range s {
		total += max(runeCells(r), 1)
	}
	if total <= limit {
		return s
	}
	cells := 0
	for i, r := range s {
		n := max(runeCells(r), 1)
		if cells+n > limit-1 {
			return s[:i] + "…"
		}
		cells += n
	}
	return s
}

func (p *Run) sizeText(bytes int64, lines int) string {
	size := protocol.FileSize(bytes)
	if lines <= 0 {
		return size
	}
	s := strings.Replace(p.words[sizeLines].Title, "#1", size, 1)
	return strings.Replace(s, "#2", strconv.Itoa(lines), 1)
}

func (p *Run) stepDone(call *toolCall, item *protocol.Item) protocol.Display {
	d := item.Detail
	if d.Check != nil {
		b := call.receipt.BrowserAction
		if d.Tool == "browser_console" && b != nil && b.Console != nil {
			check := *d.Check
			check.Errors = new(b.Console.Errors)
			d.Check = &check
		}
		if b != nil && b.Act != nil && b.Act.Keyboard != nil && !b.Act.Keyboard.Pass {
			check := *d.Check
			check.Missed = true
			d.Check = &check
		}
		return browserWords(p.words, d, call.browserAction, b)
	}
	if call.rename != nil {
		return renameDone(p.words, *call.rename, d)
	}
	k, ok := loopPhrase(d.Tool)
	switch quiet, _ := quietPhrase(d.Tool); {
	case !ok && item.Open != nil:
		return p.words[previewReady]
	case !ok:
		return p.words[quiet]
	}
	if call.drag {
		k = screenDragged
	}
	if call.rewrote && k == fileMade {
		k = fileEdited
	}
	if call.checking {
		k = checkPhrase(k)
	}
	w := p.stepWords(k, d)
	if k == videoLooked {
		w = videoDone(p.words, w, d)
	}
	if call.interpreterFile != "" {
		w = objectWords(p.words[k], call.interpreterFile)
		w.Done += " · " + interpreterLabel(d.Interpreter)
	}
	if call.size > 0 {
		w.Done += " · " + p.sizeText(call.size, call.lines)
	}
	return w
}

func calmFailure(output string) phrase {
	switch {
	case strings.Contains(output, core.ResearchFirst):
		return researchFirst
	case strings.Contains(output, core.StudyFirst):
		return studyFirst
	case strings.Contains(output, core.StudyReadFirst):
		return studyReadFirst
	}
	return otherWay
}

func (p *Run) writePreview(e core.Event) {
	v := e.ToolPreview
	if v.Name != "write_file" && v.Name != "append_file" {
		return
	}
	var args struct{ Path, Content string }
	if json.Unmarshal(v.Arguments, &args) != nil || args.Path == "" {
		return
	}
	pr, found := p.previews[v.CallID]
	pr.detail = callDetail(provider.ToolCall{Name: v.Name, Arguments: v.Arguments})
	k, _ := loopPhrase(v.Name)
	d := p.stepWords(k, pr.detail)
	d.Done = ""
	d.Summary = p.sizeText(int64(v.Bytes)*int64(len(args.Content))/int64(max(len(v.Arguments), 1)), 0)
	tail := lastLines(args.Content, 3)
	switch {
	case !found:
		pr.index = p.start(e.Sequence, protocol.Item{Kind: protocol.ItemNotice, Detail: pr.detail, Display: d, Text: tail})
		pr.shown = e.Time
	case v.Complete || e.Time.Sub(pr.shown) >= 250*time.Millisecond:
		item := &p.turn.Items[pr.index]
		item.Display, item.Text = d, tail
		p.itemChange(ItemUpdated, *item)
		pr.shown = e.Time
	}
	p.previews[v.CallID] = pr
	if v.Complete {
		p.endPreview(v.CallID)
	}
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}
