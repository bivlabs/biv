package screen

import (
	"fmt"
	"slices"
	"strings"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/charmbracelet/x/ansi"
)

type stepRuns struct {
	bursts map[p.ItemID][]p.ItemID
	tails  map[p.ItemID][]p.ItemID
	folded map[p.ItemID]bool
	open   map[p.ItemID]bool

	handouts       map[p.ItemID][]p.ItemID
	handoutHead    map[p.ItemID]p.ItemID
	handoutRunning map[p.ItemID]bool
	handoutInPlace map[p.ItemID]bool
}

func runs(m *Model) stepRuns {
	r := stepRuns{bursts: map[p.ItemID][]p.ItemID{}, tails: map[p.ItemID][]p.ItemID{}, folded: map[p.ItemID]bool{}, open: map[p.ItemID]bool{},
		handouts: map[p.ItemID][]p.ItemID{}, handoutHead: map[p.ItemID]p.ItemID{}, handoutRunning: map[p.ItemID]bool{},
		handoutInPlace: map[p.ItemID]bool{}}
	canJoin := func(head, id p.ItemID) bool {
		return m.state.Items[head].Turn == m.state.Items[id].Turn &&
			!m.printedRow[id] && (!m.printed[head] || m.printed[id])
	}
	var head p.ItemID
	var burst p.ItemID
	var key stepKey
	var handout p.ItemID
	for _, id := range m.state.Order {
		i := m.state.Items[id]
		if items.Hidden(i) {
			continue
		}
		if i.Kind == p.ItemPart && !items.TrialPart(i) {
			handoutJoin(&r, &handout, id, canJoin)
		}
		if checkMember(i) {
			if burst != "" && canJoin(burst, id) {
				r.folded[id] = true
			} else {
				if head != "" && i.State == p.ItemRunning {
					r.open[head] = true
				}
				burst = id
			}
			r.bursts[burst] = append(r.bursts[burst], id)
			head = ""
			continue
		}
		if burst != "" && i.Kind == p.ItemThinking {
			continue
		}
		burst = ""
		next := kindRunKey(m, i)
		if head != "" && next == key && canJoin(head, id) {
			r.tails[head] = append(r.tails[head], id)
			r.folded[id] = true
			continue
		}
		if head != "" && i.State == p.ItemRunning {
			r.open[head] = true
		}
		head = ""
		if next != (stepKey{}) {
			head, key = id, next
		}
	}
	if burst != "" {
		_, r.open[burst] = m.state.ActiveTurns[m.state.Items[burst].Turn]
	}
	if head != "" {
		if _, running := m.state.ActiveTurns[m.state.Items[head].Turn]; running {
			r.open[head] = true
		}
	}
	handoutSettle(&r, m)
	return r
}

type stepKey struct{ title, path, line, kind string }

func singleFile(i p.Item) bool {
	return i.Display.Title != "" && i.Detail != nil && len(i.Detail.Paths) == 1
}

func foldKey(m *Model, i p.Item) stepKey {
	if i.Kind != p.ItemTool || i.State != p.ItemCompleted || i.Open != nil {
		return stepKey{}
	}
	line := m.itemLine(i)
	if line == "" || strings.Contains(line, "\n") {
		return stepKey{}
	}
	if singleFile(i) {
		return stepKey{title: i.Display.Title, path: i.Detail.Paths[0]}
	}
	return stepKey{line: line}
}

func kindRunOf(i p.Item) string {
	if i.Detail == nil {
		return ""
	}
	switch i.Detail.Tool {
	case "read_file":
		return "files"
	case "list_files":
		return "folders"
	case "find_files", "search":
		return "searches"
	}
	return ""
}

func kindRunKey(m *Model, i p.Item) stepKey {
	key := foldKey(m, i)
	if kind := kindRunOf(i); key != (stepKey{}) && kind != "" && i.Display.Title != "" {
		return stepKey{title: i.Display.Title, kind: kind}
	}
	return key
}

func kindRunHead(m *Model, head p.ItemID, tail []p.ItemID) string {
	first := m.state.Items[head]
	kind := kindRunOf(first)
	if kind == "" {
		return ""
	}
	key, differ := foldKey(m, first), false
	paths := map[string]bool{strings.Join(first.Detail.Paths, "\x00"): true}
	for _, id := range tail {
		i := m.state.Items[id]
		differ = differ || foldKey(m, i) != key
		paths[strings.Join(i.Detail.Paths, "\x00")] = true
	}
	if !differ {
		return ""
	}
	n, words := len(paths), m.words("Read %d files", "파일 %d개 읽기 완료")
	switch kind {
	case "folders":
		words = m.words("Listed %d folders", "폴더 %d개 살펴보기 완료")
	case "searches":
		n, words = len(tail)+1, m.words("Ran %d searches", "검색 %d번 완료")
	}
	last := m.state.Items[tail[len(tail)-1]]
	last.Display.Done = fmt.Sprintf(words, n)
	return m.itemLine(last)
}

func (r stepRuns) pending(m *Model, id p.ItemID) bool {
	return r.open[id] || slices.ContainsFunc(r.bursts[id], func(member p.ItemID) bool { return m.state.Items[member].State == p.ItemRunning })
}

func (r stepRuns) line(m *Model, id p.ItemID) string {
	if r.folded[id] {
		return ""
	}
	if _, part := r.handoutHead[id]; part {
		return handoutLine(m, r, id)
	}
	if members := r.bursts[id]; len(members) > 0 {
		return burstLine(m, members, r.open[id])
	}
	tail := r.tails[id]
	if len(tail) == 0 {
		return m.itemLine(m.state.Items[id])
	}
	if head := kindRunHead(m, id, tail); head != "" {
		return head
	}
	text := m.itemLine(m.state.Items[tail[len(tail)-1]])
	times := m.frame.Theme.Dim.Render(" · " + fmt.Sprintf(m.frame.Copy.Repeat, len(tail)+1))
	return ansi.Truncate(text, m.frame.Prose-ansi.StringWidth(times), "…") + times
}
