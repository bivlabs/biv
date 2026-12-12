package present

import (
	"strconv"
	"strings"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/protocol"
)

func memoryUsed(p *Run, e core.Event) {
	if e.Memory == nil {
		return
	}
	for _, entry := range e.Memory.Entries {
		if m := entry.Metadata; m.Typed() && !m.Bundled() && m.Type != "handoff" {
			if p.memoryUsedKeys == nil {
				p.memoryUsedKeys = map[string]bool{}
			}
			p.memoryUsedKeys[entry.Scope+"\x00"+entry.Workspace+"\x00"+entry.ID] = true
		}
	}
	n := len(p.memoryUsedKeys)
	if n == 0 {
		return
	}
	d := p.words[memoryUsedMany]
	if n == 1 {
		d = p.words[memoryUsedOne]
	}
	d.Title = strings.ReplaceAll(d.Title, "#1", strconv.Itoa(n))
	detail := &protocol.ItemDetail{MemoryUsed: &protocol.MemoryUsed{Count: n}}
	if p.memoryUsedItem > 0 {
		item := &p.turn.Items[p.memoryUsedItem-1]
		if item.Detail.MemoryUsed.Count == n {
			return
		}
		item.Text, item.Display, item.Detail = d.Title, d, detail
		p.itemChange(ItemUpdated, *item)
		return
	}
	i := p.start(e.Sequence, protocol.Item{Kind: protocol.ItemNotice, Text: d.Title, Display: d, Detail: detail})
	p.finish(i, protocol.ItemCompleted)
	p.memoryUsedItem = i + 1
}
