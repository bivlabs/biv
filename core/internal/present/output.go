package present

import (
	"encoding/base64"
	"strings"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/core"
)

func (p *Run) commandOutput(e core.Event) {
	o := e.CommandOutput
	if o != nil && !strings.ContainsRune(o.Tail, utf8.RuneError) {
		p.appendOutput(o.ToolCallID, o.Bytes-int64(len(o.Tail)), o.Tail)
	}
}

func (p *Run) commandChunk(e core.Event) {
	c := e.OutputChunk
	if c == nil || p.tools[c.ToolCallID] == nil {
		return
	}
	b, err := base64.StdEncoding.DecodeString(c.Data)
	if err == nil && len(b) == c.Size {
		p.appendOutput(c.ToolCallID, c.Offset, string(b))
	}
}

func (p *Run) appendOutput(id string, offset int64, data string) {
	call := p.tools[id]
	if call == nil || offset < 0 {
		return
	}
	overlap := int64(call.output.Len()) - offset
	if overlap < 0 || overlap >= int64(len(data)) {
		return
	}
	call.output.WriteString(data[overlap:])
	item := &p.turn.Items[call.index]
	text := call.output.String()
	start := len(item.Detail.Output)
	end := start
	for end < len(text) && utf8.FullRuneInString(text[end:]) {
		r, n := utf8.DecodeRuneInString(text[end:])
		if r == utf8.RuneError && n == 1 {
			break
		}
		end += n
	}
	if end > start {
		item.Detail.Output = text[:end]
		p.delta(call.index, "", text[start:end])
	}
}
