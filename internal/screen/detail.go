package screen

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/view"
)

type detailView struct {
	item           p.Item
	previewFailure string
	earlier        []p.Item
	members        []p.Item
	loaded         *detailLoaded
	cancel         context.CancelFunc
	rows           []string
	top            int
}

type detailLoaded struct {
	owner   *detailView
	text    string
	detail  *p.ItemDetail
	output  string
	earlier []string
	members []detailLoaded
	times   map[p.ItemID]p.ItemTime
	failed  bool
}

func outputRef(i p.Item) p.BlobRef {
	if i.Detail != nil {
		return i.Detail.OutputRef
	}
	return ""
}

func (m *Model) openDetail(i p.Item) tea.Cmd {
	m.closeDetail()
	d := &detailView{item: i, earlier: replacedBefore(m.state, i), members: detailTail(m, i)}
	m.detail = d
	m.drawDetail()
	thread := cmp.Or(m.options.Thread, m.state.TurnThreads[i.Turn])
	readTimes := len(d.members) > 0 && m.options.Connection != nil && thread != ""
	if !readTimes && !detailRemote(d) {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	c, earlier, members := m.options.Connection, d.earlier, d.members
	return func() tea.Msg {
		defer cancel()
		r := detailLoaded{owner: d}
		r.failed = remote(i, earlier) && !r.read(ctx, c, i, earlier)
		r.members = make([]detailLoaded, len(members))
		for k, member := range members {
			if remote(member, nil) {
				r.members[k].failed = !r.members[k].read(ctx, c, member, nil)
			}
		}
		if readTimes {
			ids := make([]p.ItemID, 1, len(members)+1)
			ids[0] = i.ID
			for _, member := range members {
				ids = append(ids, member.ID)
			}
			r.times = readItemTimes(ctx, c, thread, ids)
		}
		return r
	}
}

func readItemTimes(ctx context.Context, c *conn.Client, thread p.ThreadID, ids []p.ItemID) map[p.ItemID]p.ItemTime {
	times := make(map[p.ItemID]p.ItemTime)
	for batch := range slices.Chunk(ids, p.MaxItemTimes) {
		if ctx.Err() != nil {
			return nil
		}
		reply, err := c.ItemTimes(ctx, p.ItemTimesParams{Thread: thread, Items: batch})
		if err != nil {
			var fault *p.Error
			if errors.As(err, &fault) && fault.Code == p.CodeMethodNotFound {
				return nil
			}
			continue
		}
		for _, entry := range reply.Times {
			times[entry.Item] = entry
		}
	}
	return times
}

func detailTail(m *Model, i p.Item) []p.Item {
	if i.Kind == p.ItemPart {
		return handoutTail(m, i)
	}
	if i.Kind != p.ItemTool {
		return nil
	}
	r := runs(m)
	ids := r.tails[i.ID]
	if burst := r.bursts[i.ID]; len(burst) > 0 {
		ids = burst[1:]
	}
	var tail []p.Item
	for _, id := range ids {
		tail = append(tail, m.state.Items[id])
	}
	return tail
}

func detailRemote(d *detailView) bool {
	if remote(d.item, d.earlier) {
		return true
	}
	for _, i := range d.members {
		if remote(i, nil) {
			return true
		}
	}
	return false
}

func sameRefs(a, b p.Item) bool {
	return a.ID == b.ID && a.TextRef == b.TextRef && a.DetailRef == b.DetailRef && outputRef(a) == outputRef(b)
}

func replacedBefore(s view.State, i p.Item) []p.Item {
	if i.Kind != p.ItemMessage || i.Role != p.RoleBiv || i.Superseded {
		return nil
	}
	var earlier []p.Item
	for _, id := range s.Order {
		if id == i.ID {
			break
		}
		if e := s.Items[id]; e.Turn == i.Turn && e.Superseded {
			earlier = append(earlier, e)
		}
	}
	return earlier
}

func remote(i p.Item, earlier []p.Item) bool {
	for _, e := range earlier {
		if e.TextRef != "" {
			return true
		}
	}
	return i.TextRef != "" || i.DetailRef != "" || outputRef(i) != ""
}

func (r *detailLoaded) read(ctx context.Context, c *conn.Client, i p.Item, earlier []p.Item) bool {
	if c == nil {
		return false
	}
	var buf bytes.Buffer
	if i.DetailRef != "" {
		if c.ReadBlob(ctx, i.DetailRef, &buf) != nil || json.Unmarshal(buf.Bytes(), &r.detail) != nil || r.detail == nil {
			return false
		}
		i.Detail = r.detail
		buf.Reset()
	}
	if ref := outputRef(i); ref != "" {
		if c.ReadBlob(ctx, ref, &buf) != nil {
			return false
		}
		r.output = buf.String()
		buf.Reset()
	}
	if i.TextRef != "" {
		if c.ReadBlob(ctx, i.TextRef, &buf) != nil {
			return false
		}
		r.text = buf.String()
	}
	r.earlier = make([]string, len(earlier))
	for k, e := range earlier {
		if e.TextRef == "" {
			continue
		}
		buf.Reset()
		if c.ReadBlob(ctx, e.TextRef, &buf) != nil {
			return false
		}
		r.earlier[k] = buf.String()
	}
	return true
}

func (m *Model) closeDetail() {
	if d := m.detail; d != nil && d.cancel != nil {
		d.cancel()
	}
	m.detail = nil
}

func (m *Model) refreshDetail() tea.Cmd {
	d := m.detail
	if d == nil {
		return nil
	}
	i, ok := m.state.Items[d.item.ID]
	if !ok {
		m.closeDetail()
		return nil
	}
	if d.previewFailure != "" {
		return nil
	}
	tail := detailTail(m, i)
	if !sameRefs(i, d.item) || !slices.EqualFunc(tail, d.members, sameRefs) {
		return m.openDetail(i)
	}
	d.item, d.members = i, tail
	return nil
}

func (m *Model) drawDetail() {
	d, f := m.detail, m.frame
	if d == nil || f.Size == parts.Tiny {
		return
	}
	i := d.item
	switch {
	case d.previewFailure != "":
		d.rows = items.Detail(p.Item{Display: i.Display, Text: d.previewFailure}, f)
	case d.loaded != nil && d.loaded.failed && len(d.members) == 0:
		d.rows = []string{"  " + f.Copy.Detail.Unavailable}
	case d.loaded == nil && detailRemote(d):
		d.rows = []string{"  " + f.Copy.Detail.Loading}
	default:
		var times map[p.ItemID]p.ItemTime
		if d.loaded != nil {
			times = d.loaded.times
		}
		d.rows = items.MemberDetail(resolvedItem(i, d.loaded), f, times[i.ID], false)
		if d.loaded != nil && d.loaded.failed {
			d.rows = append(d.rows, "  "+f.Copy.Detail.Unavailable)
		}
		for k, member := range d.members {
			var r *detailLoaded
			if d.loaded != nil {
				r = &d.loaded.members[k]
			}
			d.rows = append(d.rows, "")
			d.rows = append(d.rows, items.MemberDetail(resolvedItem(member, r), f, times[member.ID], true)...)
			if r != nil && r.failed {
				d.rows = append(d.rows, "  "+f.Copy.Detail.Unavailable)
			}
		}
		for k, e := range d.earlier {
			if r := d.loaded; r != nil && e.TextRef != "" {
				e.Text = r.earlier[k]
			}
			d.rows = append(append(d.rows, ""), items.Detail(e, f)...)
		}
	}
	d.top = min(d.top, max(0, len(d.rows)-f.DetailRoom()))
}

func resolvedItem(i p.Item, r *detailLoaded) p.Item {
	if r == nil || r.failed {
		return i
	}
	if i.TextRef != "" {
		i.Text = r.text
	}
	if i.DetailRef != "" {
		i.Detail = r.detail
	}
	if outputRef(i) != "" {
		i.Detail = new(*i.Detail)
		i.Detail.Output = r.output
	}
	return i
}

func (m *Model) scrollDetail(key string) {
	d := m.detail
	room := m.frame.DetailRoom()
	last := max(0, len(d.rows)-room)
	switch key {
	case "up":
		d.top--
	case "down":
		d.top++
	case "pgup":
		d.top -= room
	case "pgdown":
		d.top += room
	case "home":
		d.top = 0
	case "end":
		d.top = last
	}
	d.top = max(0, min(d.top, last))
}

func detailFrame(m *Model) string {
	d, f := m.detail, m.frame
	id := d.item.ID
	return f.DetailFrame(d.rows[d.top:min(len(d.rows), d.top+f.DetailRoom())], idPosition(m.visible(), id), len(m.visible()), m.canOpen(id), exitNotice(m))
}
