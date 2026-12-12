package screen

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

type visibleItem struct {
	id  p.ItemID
	row int
}

type seenItem struct {
	ID    p.ItemID    `json:"id"`
	State p.ItemState `json:"state"`
}

func remember(m *Model, id p.ItemID) {
	if m.draftPath == "" || id == "" && m.history.Thread.ID == "" {
		return
	}
	next := seenItem{id, m.state.Items[id].State}
	if last := m.lastSeen; last != nil {
		if next == *last || id == "" {
			return
		}
		if id != last.ID && slices.Index(m.state.Order, id) < slices.Index(m.state.Order, last.ID) {
			return
		}
	}
	data, err := json.Marshal(next)
	if err != nil || storeDraft(m.draftPath+".seen", string(data)) != nil {
		seenSaveFailed(m)
		return
	}
	m.lastSeen = &next
}

func seenSaveFailed(m *Model) {
	m.notice = m.words("Couldn't save your place.", "대화에서 본 위치를 저장하지 못했어요.")
}

func seenReadFailed(m *Model) {
	m.notice = m.words("Couldn't read your saved place.", "저장한 대화 위치를 읽지 못했어요.")
}

func attachHistory(m *Model, h p.ThreadReadResult) {
	if h.Thread.ID != m.options.Thread {
		m.printed = make(map[p.ItemID]bool)
		m.printedRow = make(map[p.ItemID]bool)
	}
	m.list, m.history = nil, h
	m.options.Thread, m.options.Workspace = h.Thread.ID, h.Thread.Workspace
	m.options.RedirectedFromHome = m.options.RedirectedFromHome && h.Thread.Workspace == m.folder
	m.focus, m.scroll, m.headerPrinted = "", 0, false
	m.gates = gateSlot{peer: m.gates.peer}
	m.composer = composer{peer: m.peer, readClipboard: m.readClipboard}
	m.restoreDraft()
	m.lastSeen, m.away = nil, nil
	if m.draftPath != "" {
		data, err := os.ReadFile(m.draftPath + ".seen")
		var seen seenItem
		switch {
		case err == nil && json.Unmarshal(data, &seen) == nil:
			m.lastSeen = &seen
		case !errors.Is(err, os.ErrNotExist):
			seenReadFailed(m)
		}
	}
	m.state = project(m, m.live)
	m.syncGates()
	m.away = awaySummary(m)
}

func project(m *Model, live view.State) view.State {
	id := m.options.Thread
	if id == "" || live.TurnThreads == nil && m.history.Thread.ID == "" {
		return live
	}
	h := m.history
	v := live
	v.Order, v.Items = nil, make(map[p.ItemID]p.Item)
	if h.Thread.ID == id {
		v.Threads = maps.Clone(live.Threads)
		if v.Threads == nil {
			v.Threads = make(map[p.ThreadID]p.Thread)
		}
		if t := v.Threads[id]; t.ID == "" || t.UpdatedAt.Before(h.Thread.UpdatedAt) {
			v.Threads[id] = h.Thread
		}
	}
	owners := make(map[p.TurnID]bool)
	put := func(i p.Item) {
		if _, exists := v.Items[i.ID]; !exists {
			v.Order = append(v.Order, i.ID)
		}
		v.Items[i.ID] = i
	}
	for _, turn := range h.Turns {
		owners[turn.ID] = turn.Thread == id
		for _, i := range turn.Items {
			put(i)
		}
	}
	for _, itemID := range live.Order {
		i := live.Items[itemID]
		if live.TurnThreads[i.Turn] != id && live.ActiveTurns[i.Turn].Thread != id && !owners[i.Turn] {
			continue
		}
		if old, ok := v.Items[i.ID]; ok && old.State != p.ItemRunning && i.State == p.ItemRunning {
			continue
		}
		put(i)
	}
	return v
}

func awaySummary(m *Model) []string {
	seen := m.lastSeen
	if seen == nil {
		return nil
	}
	start := 0
	if seen.ID != "" {
		start = slices.Index(m.state.Order, seen.ID)
		if start < 0 {
			return nil
		}
		if seen.State != p.ItemRunning {
			start++
		}
	}
	var bits []string
	for _, id := range m.state.Order[start:] {
		i := m.state.Items[id]
		if i.State != p.ItemCompleted || i.Role == p.RoleUser {
			continue
		}
		line := i.Display.Done
		if line == "" && i.Kind == p.ItemMessage {
			line = i.Text
		}
		if line == "" {
			line = i.Display.Title
		}
		if line = gateText(line); line != "" {
			bits = append(bits, line)
		}
		if len(bits) == 3 {
			break
		}
	}
	var waiting []string
	for _, g := range m.gates.queue {
		waiting = append(waiting, gateText(g.display().Title))
	}
	if len(waiting) > 0 {
		bits = append(bits, m.words("Needs you: ", "응답 대기: ")+strings.Join(waiting, ", "))
	}
	return bits
}

func awayLine(m *Model) string {
	bits := slices.Clone(m.away)
	prefix := m.words("While you were away: ", "자리를 비운 사이: ")
	space := m.frame.Width - ansi.StringWidth(prefix) - 3*(len(bits)-1)
	for i, bit := range bits {
		reserve := 0
		for _, next := range bits[i+1:] {
			reserve += min(ansi.StringWidth(next), max(1, space/(len(bits)-i)))
		}
		bits[i] = ansi.Truncate(bit, max(1, space-reserve), "…")
		space -= ansi.StringWidth(bits[i])
	}
	return m.frame.Theme.Info.Render(prefix + strings.Join(bits, " · "))
}
