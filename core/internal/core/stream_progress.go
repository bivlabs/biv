package core

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/provider"
)

const (
	thinkingFlushEvery = 100 * time.Millisecond
	previewEvery       = 250 * time.Millisecond
	previewStringLimit = 4 << 10
)

type ToolPreview struct {
	CallID    string          `json:"call_id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	Bytes     int             `json:"bytes"`
	Truncated bool            `json:"truncated,omitempty"`
	Complete  bool            `json:"complete,omitempty"`
}

type CommandOutput struct {
	ToolCallID string `json:"tool_call_id"`
	Tail       string `json:"tail"`
	Bytes      int64  `json:"bytes"`
}

type progressStream struct {
	j           *journal
	thinking    strings.Builder
	thought     time.Time
	calls       map[string]*previewCall
	maskBrowser bool
	pendingActs []ToolPreview
}

type previewCall struct {
	name      string
	raw       strings.Builder
	sent      time.Time
	dirty     bool
	done      bool
	last      json.RawMessage
	truncated bool
}

func newProgressStream(j *journal) *progressStream {
	return &progressStream{j: j, calls: make(map[string]*previewCall)}
}

func (p *progressStream) report(progress provider.Progress) error {
	switch progress.Kind {
	case provider.ProgressThinking:
		p.thinking.WriteString(progress.Text)
		if time.Since(p.thought) < thinkingFlushEvery {
			return nil
		}
		return p.flushThinking()
	case provider.ProgressToolCall:
		if err := p.flushThinking(); err != nil {
			return err
		}
		call := p.calls[progress.CallID]
		if call == nil {
			call = &previewCall{name: progress.Name}
			p.calls[progress.CallID] = call
			call.raw.WriteString(progress.Text)
			return p.preview(progress.CallID, call)
		}
		call.raw.WriteString(progress.Text)
		call.dirty = true
		if time.Since(call.sent) < previewEvery {
			return nil
		}
		return p.preview(progress.CallID, call)
	case provider.ProgressToolCallDone:
		if err := p.flushThinking(); err != nil {
			return err
		}
		call := p.calls[progress.CallID]
		if call == nil || call.done {
			return nil
		}
		call.done = true
		return p.preview(progress.CallID, call)
	}
	return nil
}

func (p *progressStream) flushThinking() error {
	p.thought = time.Now()
	if p.thinking.Len() == 0 {
		return nil
	}
	text := p.thinking.String()
	p.thinking.Reset()
	return p.j.stageDelta("thinking_delta", text)
}

func (p *progressStream) flushRemaining() error {
	if err := p.flushThinking(); err != nil {
		return err
	}
	ids := make([]string, 0, len(p.calls))
	for id, call := range p.calls {
		if call.dirty && !call.done {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		if err := p.preview(id, p.calls[id]); err != nil {
			return err
		}
	}
	return nil
}

func (p *progressStream) preview(id string, call *previewCall) error {
	call.sent, call.dirty = time.Now(), false
	raw := call.raw.String()
	if p.maskBrowser && (call.name == "browser_open" || call.name == "show_in_browser") {
		if closed, ok := closePartialJSON(raw); ok {
			raw = string(browserJournalCall(provider.ToolCall{Name: call.name, Arguments: json.RawMessage(closed)}, false).Arguments)
		} else {
			raw = "{}"
		}
	}
	if arguments, truncated, ok := previewArguments(raw); ok {
		call.last, call.truncated = arguments, truncated
	} else if call.last == nil {
		call.last = json.RawMessage(`{}`)
	}
	preview := ToolPreview{CallID: id, Name: call.name, Arguments: call.last, Bytes: call.raw.Len(), Truncated: call.truncated, Complete: call.done}
	if p.maskBrowser && call.name == "browser_act" {
		p.pendingActs = append(p.pendingActs, preview)
		return nil
	}
	return p.j.append(Event{Kind: "tool_call_preview", ToolPreview: &preview})
}

func (p *progressStream) flushBrowserActs(calls []provider.ToolCall, masked, hooks, failed bool) error {
	if len(p.pendingActs) == 0 {
		return nil
	}
	public := make(map[string]bool)
	for _, call := range calls {
		if call.Name == "browser_open" {
			masked = masked || hooks || lookupTool(call)
		} else if call.Name == "browser_act" {
			public[call.ID] = masked
		}
	}
	for _, v := range p.pendingActs {
		if mask, known := public[v.CallID]; mask || !known || failed {
			v.Arguments = browserJournalCall(provider.ToolCall{Name: v.Name, Arguments: v.Arguments}, true).Arguments
		}
		if err := p.j.append(Event{Kind: "tool_call_preview", ToolPreview: &v}); err != nil {
			return err
		}
	}
	return nil
}

func previewArguments(raw string) (json.RawMessage, bool, bool) {
	closed, ok := closePartialJSON(raw)
	if !ok {
		return nil, false, false
	}
	decoder := json.NewDecoder(strings.NewReader(closed))
	decoder.UseNumber()
	var value map[string]any
	if decoder.Decode(&value) != nil || value == nil {
		return nil, false, false
	}
	truncated := boundStrings(value)
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, false, false
	}
	return encoded, truncated, true
}

func closePartialJSON(raw string) (string, bool) {
	text, inString := raw, false
scan:
	for i := 0; i < len(raw); i++ {
		if !inString {
			inString = raw[i] == '"'
			continue
		}
		switch raw[i] {
		case '"':
			inString = false
		case '\\':
			step := 1
			if i+1 < len(raw) && raw[i+1] == 'u' {
				step = 5
			}
			if i+step >= len(raw) {
				text = raw[:i]
				break scan
			}
			i += step
		}
	}
	if inString {
		text += `"`
	}
	type frame struct{ object, wantKey bool }
	var stack, safeStack []frame
	safe := -1
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	afterValue := func() {
		if n := len(stack); n > 0 && stack[n-1].object {
			stack[n-1].wantKey = true
		}
		safe, safeStack = int(decoder.InputOffset()), slices.Clone(stack)
	}
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch t := token.(type) {
		case json.Delim:
			switch t {
			case '{', '[':
				stack = append(stack, frame{object: t == '{', wantKey: t == '{'})
				safe, safeStack = int(decoder.InputOffset()), slices.Clone(stack)
			default:
				stack = stack[:len(stack)-1]
				afterValue()
			}
		case string:
			if n := len(stack); n > 0 && stack[n-1].object && stack[n-1].wantKey {
				stack[n-1].wantKey = false
				continue
			}
			afterValue()
		default:
			afterValue()
		}
	}
	if safe < 0 {
		return "", false
	}
	var closed strings.Builder
	closed.WriteString(text[:safe])
	for i := len(safeStack) - 1; i >= 0; i-- {
		if safeStack[i].object {
			closed.WriteByte('}')
		} else {
			closed.WriteByte(']')
		}
	}
	return closed.String(), true
}

func boundStrings(value any) bool {
	truncated := false
	bound := func(item any) (any, bool) {
		if s, ok := item.(string); ok && len(s) > previewStringLimit {
			cut := len(s) - previewStringLimit
			for cut < len(s) && !utf8.RuneStart(s[cut]) {
				cut++
			}
			return s[cut:], true
		}
		return item, boundStrings(item)
	}
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			var cut bool
			v[key], cut = bound(item)
			truncated = truncated || cut
		}
	case []any:
		for i, item := range v {
			var cut bool
			v[i], cut = bound(item)
			truncated = truncated || cut
		}
	}
	return truncated
}
