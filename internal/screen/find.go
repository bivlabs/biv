package screen

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/bivlabs/biv/internal/screen/parts"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const findLimit = 500

type findView struct {
	open     bool
	query    editor
	lines    []findLine
	matches  []parts.FindMatch
	hits     []int
	selected int
	top      int
	times    map[p.ItemID]time.Time
	asking   *findTimesRequest
}

type findLine struct {
	item       p.ItemID
	who, text  string
	folded     string
	start, end []int32
	at         time.Time
}

type findTimesRequest struct{ cancel context.CancelFunc }

type findTimes struct {
	owner *findTimesRequest
	times map[p.ItemID]time.Time
}

func init() {
	register(feature{
		name: "find", rank: 30,
		claim:      findClaim,
		synced:     findSynced,
		message:    findMessage,
		viewOpen:   func(m *Model) bool { return slot[findView](m).open },
		viewKey:    findKey,
		viewFrame:  findFrame,
		viewCursor: findCursor,
		closeView:  closeFind,
	})
}

func findClaim(m *Model, k tea.KeyPressMsg) (bool, tea.Cmd) {
	if k.String() != "ctrl+f" || m.detail != nil || m.gates.front() != nil {
		return false, nil
	}
	v := slot[findView](m)
	*v = findView{open: true, times: v.times}
	findIndex(m, v)
	return true, findAskTimes(m, v)
}

func findKey(m *Model, k tea.KeyPressMsg) tea.Cmd {
	v := slot[findView](m)
	switch key := k.String(); key {
	case "esc":
		closeFind(m)
		return m.commitFinished()
	case "enter":
		if v.selected >= len(v.hits) {
			return nil
		}
		closeFind(m)
		m.focus, m.scroll = findTarget(m, v.lines[v.hits[v.selected]].item), 0
		return m.commitFinished()
	case "up", "down":
		v.selected += map[string]int{"up": -1, "down": 1}[key]
		v.selected = max(0, min(v.selected, len(v.matches)-1))
		findKeepVisible(m, v)
	default:
		old := v.query.text
		if !v.query.edit(key) && k.Text != "" {
			v.query.insertFrom(strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(k.Text), true)
		}
		if v.query.text != old {
			findSearch(v)
		}
	}
	return nil
}

func closeFind(m *Model) {
	v := slot[findView](m)
	if v.asking != nil {
		v.asking.cancel()
		v.asking = nil
	}
	v.open = false
}

func findTarget(m *Model, id p.ItemID) p.ItemID {
	r := runs(m)
	if !r.folded[id] {
		return id
	}
	for head, tail := range r.tails {
		if slices.Contains(tail, id) {
			return head
		}
	}
	for head, burst := range r.bursts {
		if slices.Contains(burst, id) {
			return head
		}
	}
	return id
}

func findFrameOf(m *Model) parts.Frame {
	f := m.frame
	f.Full = true
	return f
}

func findState(m *Model, v *findView) parts.FindState {
	return parts.FindState{Query: v.query.text, Caret: v.query.pos, Matches: v.matches, Selected: v.selected, Top: v.top, Now: m.now()}
}

func findKeepVisible(m *Model, v *findView) {
	v.top, _ = parts.FindVisible(findFrameOf(m), findState(m, v), exitNotice(m))
}

func findFrame(m *Model) string {
	s := findState(m, slot[findView](m))
	return parts.FindFrame(findFrameOf(m), m.options.Workspace, m.options.RedirectedFromHome, s, exitNotice(m))
}

func findCursor(m *Model) *tea.Cursor {
	x, y := parts.FindQueryCursor(findFrameOf(m), findState(m, slot[findView](m)))
	return tea.NewCursor(x, y)
}

func findSynced(m *Model) tea.Cmd {
	v := slot[findView](m)
	if !v.open {
		return nil
	}
	var chosen findLine
	had := v.selected < len(v.hits)
	if had {
		chosen = v.lines[v.hits[v.selected]]
	}
	top := v.top
	findIndex(m, v)
	findSearch(v)
	if had {
		if k := slices.IndexFunc(v.hits, func(h int) bool {
			return v.lines[h].item == chosen.item && v.lines[h].text == chosen.text
		}); k >= 0 {
			v.selected, v.top = k, top
		}
	}
	findKeepVisible(m, v)
	return nil
}

func findIndex(m *Model, v *findView) {
	starts := make(map[p.TurnID]time.Time)
	for _, t := range m.history.Turns {
		starts[t.ID] = t.StartedAt
	}
	for _, t := range m.state.FailedTurns {
		starts[t.ID] = t.StartedAt
	}
	for id, t := range m.state.ActiveTurns {
		starts[id] = t.StartedAt
	}
	fold := cases.Fold()
	v.lines = nil
	for _, id := range m.state.Order {
		i := m.state.Items[id]
		if items.Hidden(i) || i.Kind == p.ItemThinking {
			continue
		}
		at := v.times[id]
		if at.IsZero() {
			at = starts[i.Turn]
		}
		for _, text := range findTexts(i) {
			for line := range strings.SplitSeq(text, "\n") {
				if strings.TrimSpace(line) == "" {
					continue
				}
				l := findLine{item: id, who: findWho(i), text: line, at: at}
				l.folded, l.start, l.end = foldLine(fold, line)
				v.lines = append(v.lines, l)
			}
		}
	}
}

func findWho(i p.Item) string {
	switch {
	case i.Kind != p.ItemMessage:
		return "step"
	case i.Role == p.RoleUser:
		return "you"
	default:
		return "biv"
	}
}

func findTexts(i p.Item) []string {
	if i.Kind == p.ItemMessage && i.Text != "" {
		return []string{i.Text}
	}
	d := i.Display
	status := d.Done
	if i.State == p.ItemRunning {
		status = d.Doing
	}
	var texts []string
	for _, s := range []string{d.Title, status, d.Summary, d.Next} {
		if s != "" && !slices.Contains(texts, s) {
			texts = append(texts, s)
		}
	}
	return texts
}

func foldLine(fold cases.Caser, s string) (folded string, start, end []int32) {
	var b strings.Builder
	for i := 0; i < len(s); {
		n := norm.NFC.NextBoundaryInString(s[i:], true)
		seg := fold.String(norm.NFC.String(s[i : i+n]))
		for range len(seg) {
			start, end = append(start, int32(i)), append(end, int32(i+n))
		}
		b.WriteString(seg)
		i += n
	}
	return b.String(), start, end
}

func findSearch(v *findView) {
	v.matches, v.hits, v.selected, v.top = nil, nil, 0, 0
	if strings.TrimSpace(v.query.text) == "" {
		return
	}
	q := cases.Fold().String(norm.NFC.String(v.query.text))
	for k, l := range v.lines {
		a := strings.Index(l.folded, q)
		if a < 0 {
			continue
		}
		v.hits = append(v.hits, k)
		v.matches = append(v.matches, parts.FindMatch{Who: l.who, Text: l.text, Start: int(l.start[a]), End: int(l.end[a+len(q)-1]), At: l.at})
		if len(v.matches) == findLimit {
			return
		}
	}
}

func findAskTimes(m *Model, v *findView) tea.Cmd {
	c := m.options.Connection
	thread := m.options.Thread
	var ids []p.ItemID
	for _, l := range v.lines {
		if _, known := v.times[l.item]; !known && (len(ids) == 0 || ids[len(ids)-1] != l.item) {
			ids = append(ids, l.item)
		}
		thread = cmp.Or(thread, m.state.TurnThreads[m.state.Items[l.item].Turn])
	}
	if c == nil || thread == "" || len(ids) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	req := &findTimesRequest{cancel}
	v.asking = req
	return func() tea.Msg {
		defer cancel()
		times := make(map[p.ItemID]time.Time)
		for id, entry := range readItemTimes(ctx, c, thread, ids) {
			times[id] = entry.At
		}
		return findTimes{owner: req, times: times}
	}
}

func findMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	r, ok := msg.(findTimes)
	if !ok {
		return false, nil
	}
	v := slot[findView](m)
	if r.owner != v.asking {
		return true, nil
	}
	v.asking = nil
	if v.times == nil {
		v.times = make(map[p.ItemID]time.Time)
	}
	for id, at := range r.times {
		v.times[id] = at
	}
	for k := range v.lines {
		if at, ok := r.times[v.lines[k].item]; ok {
			v.lines[k].at = at
		}
	}
	for k, h := range v.hits {
		v.matches[k].At = v.lines[h].at
	}
	return true, nil
}
