package present

import (
	"strconv"
	"strings"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/protocol"
)

func picturesKept(p *Run, e core.Event) {
	n := e.PicturesKept
	if n == nil || n.Count < 1 {
		return
	}
	d := p.words[picturesKeptMany]
	if n.Count == 1 {
		d = p.words[picturesKeptOne]
	}
	d.Done = strings.ReplaceAll(d.Done, "#1", strconv.Itoa(n.Count))
	kept := *n
	i := p.start(e.Sequence, protocol.Item{Kind: protocol.ItemNotice, Text: d.Done, Display: d, Detail: &protocol.ItemDetail{PicturesKept: &kept}})
	p.finish(i, protocol.ItemCompleted)
}

func picturesHeld(p *Run, e core.Event) {
	d := p.words[picturesHeldEarlier]
	i := p.start(e.Sequence, protocol.Item{Kind: protocol.ItemNotice, Text: d.Done, Display: d})
	p.finish(i, protocol.ItemCompleted)
}
