package provider

import (
	"bytes"
	"encoding/json"
	"slices"
	"unicode/utf8"
)

type WorkDisposition struct {
	Kind          string          `json:"kind"`
	SummaryQuote  string          `json:"summary_quote"`
	ReasonQuote   string          `json:"reason_quote,omitempty"`
	Remaining     []WorkRemaining `json:"remaining"`
	Decisions     []WorkDecision  `json:"decisions"`
	Evidence      []WorkEvidence  `json:"evidence"`
	ResolvesQuote string          `json:"resolves_quote,omitempty"`
}

type WorkRemaining struct {
	Quote       string `json:"quote"`
	ReasonQuote string `json:"reason_quote"`
}

type WorkDecision struct {
	Source     string `json:"source"`
	Quote      string `json:"quote"`
	ToolCallID string `json:"tool_call_id,omitempty"`
	ChoiceID   string `json:"choice_id,omitempty"`
}

type WorkEvidence struct {
	RunID      string `json:"run_id,omitempty"`
	ToolCallID string `json:"tool_call_id"`
}

const WorkDispositionName = "pp_work_disposition_v1"
const WorkDispositionArgsLimit = 4 << 20

const WorkFrameLimit = 8 * WorkDispositionArgsLimit

type WorkWire struct {
	Offered      bool
	ordinaryName bool
}

func (in Input) WorkWire() WorkWire {
	for _, t := range in.Tools {
		if t.Name == WorkDispositionName {
			return WorkWire{ordinaryName: true}
		}
	}
	return WorkWire{Offered: in.WorkDisposition}
}

func (w WorkWire) Private(name string) bool { return !w.ordinaryName && name == WorkDispositionName }

func WorkTool() Tool {
	return Tool{Name: WorkDispositionName, Description: "Optionally report this response's work disposition. public_answer must be the exact public reply. Quote the reply for summary, reasons and remaining work. Decisions select actual owner input or question answers; evidence selects actual tool calls. This item performs no action.", Parameters: json.RawMessage(workSchema)}
}

const workSchema = `{
 "type":"object","additionalProperties":false,"required":["version","public_answer","disposition"],"properties":{
 "version":{"type":"integer","enum":[1]},"public_answer":{"type":"string"},
 "disposition":{"type":"object","additionalProperties":false,"required":["kind","summary_quote","remaining","decisions","evidence"],"properties":{
 "kind":{"type":"string","enum":["completed","answered","deferred","partial","blocked"]},
 "summary_quote":{"type":"string","minLength":1,"maxLength":512},"reason_quote":{"type":"string","minLength":1,"maxLength":1024},"resolves_quote":{"type":"string","minLength":1,"maxLength":4096},
 "remaining":{"type":"array","maxItems":16,"items":{"type":"object","additionalProperties":false,"required":["quote","reason_quote"],"properties":{"quote":{"type":"string","minLength":1,"maxLength":4096},"reason_quote":{"type":"string","minLength":1,"maxLength":1024}}}},
 "decisions":{"type":"array","maxItems":16,"items":{"anyOf":[
 {"type":"object","additionalProperties":false,"required":["source","quote"],"properties":{"source":{"enum":["owner_input"]},"quote":{"type":"string","minLength":1}}},
 {"type":"object","additionalProperties":false,"required":["source","quote","tool_call_id"],"properties":{"source":{"enum":["question_answer"]},"quote":{"type":"string","minLength":1},"tool_call_id":{"type":"string","minLength":1},"choice_id":{"type":"string","minLength":1}}}]}},
 "evidence":{"type":"array","maxItems":32,"items":{"type":"object","additionalProperties":false,"required":["tool_call_id"],"properties":{"tool_call_id":{"type":"string","minLength":1},"run_id":{"type":"string","minLength":1}}}}
 }}}}`

type WorkCandidates struct {
	size   int
	count  int
	answer string
	d      *WorkDisposition
}

func (c *WorkCandidates) Budget() int { return WorkDispositionArgsLimit - c.size }

func (c *WorkCandidates) Overflow() {
	*c = WorkCandidates{size: WorkDispositionArgsLimit, count: 1}
}

func (c *WorkCandidates) Add(raw []byte) {
	if len(raw) > c.Budget() {
		c.Overflow()
		return
	}
	c.size += len(raw)
	c.count++
	fields, valid := workObject(raw, "version", "public_answer", "disposition")
	answer := fields.text("public_answer")
	disp := fields["disposition"]
	if len(disp) > 64<<10 {
		valid = false
	}
	if c.count != 1 {
		if c.answer != answer {
			c.answer = ""
		}
		c.d = nil
		return
	}
	c.answer = answer
	if answer != "" && valid && string(fields["version"]) == "1" {
		c.d = decodeDisposition(disp)
	}
}

func (c WorkCandidates) Finish(turn *Turn, emit func(string) error) (bool, error) {
	if c.answer == "" {
		return false, nil
	}
	candidate := c.d
	if len(turn.ToolCalls) != 0 || len(turn.Hosted) != 0 {
		candidate = nil
	}
	if turn.Text != "" {
		if turn.Text == c.answer {
			turn.WorkDisposition = candidate
		}
		return false, nil
	}
	if emit != nil {
		if err := emit(c.answer); err != nil {
			return false, err
		}
	}
	turn.Text, turn.WorkDisposition = c.answer, candidate
	return true, nil
}

type workFields map[string]json.RawMessage

func workObject(raw []byte, keys ...string) (workFields, bool) {
	if !json.Valid(raw) {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	t, err := dec.Token()
	if err != nil || t != json.Delim('{') {
		return nil, false
	}
	fields := make(workFields, len(keys))
	valid := true
	for dec.More() {
		key, err := dec.Token()
		var v json.RawMessage
		if err != nil || dec.Decode(&v) != nil {
			return nil, false
		}
		k, ok := key.(string)
		if !ok || !slices.Contains(keys, k) {
			valid = false
			continue
		}
		if _, dup := fields[k]; dup {
			valid = false
			v = nil
		}
		fields[k] = v
	}
	return fields, valid
}

func (f workFields) text(key string) string {
	raw := f[key]
	var value string
	if !utf8.Valid(raw) || json.Unmarshal(raw, &value) != nil {
		return ""
	}
	if bytes.ContainsRune([]byte(value), utf8.RuneError) {
		for i := 0; i < len(raw); i++ {
			if raw[i] != '\\' {
				continue
			}
			i++
			if raw[i] != 'u' {
				continue
			}
			hex := bytes.ToLower(raw[i+1 : i+5])
			i += 4
			if hex[0] != 'd' || hex[1] < '8' {
				continue
			}
			if hex[1] >= 'c' || i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
				return ""
			}
			low := bytes.ToLower(raw[i+3 : i+7])
			if low[0] != 'd' || low[1] < 'c' {
				return ""
			}
			i += 6
		}
	}
	return value
}

func (f workFields) optional(key string, limit int) bool {
	_, present := f[key]
	return !present || f.text(key) != "" && len(f.text(key)) <= limit
}

func workArray[T any](raw []byte, limit int, parse func(json.RawMessage) (T, bool)) ([]T, bool) {
	var values []json.RawMessage
	if json.Unmarshal(raw, &values) != nil || values == nil || len(values) > limit {
		return nil, false
	}
	result := make([]T, 0, len(values))
	for _, v := range values {
		item, ok := parse(v)
		if !ok {
			return nil, false
		}
		result = append(result, item)
	}
	return result, true
}

func decodeDisposition(raw []byte) *WorkDisposition {
	f, ok := workObject(raw, "kind", "summary_quote", "reason_quote", "resolves_quote", "remaining", "decisions", "evidence")
	d := WorkDisposition{Kind: f.text("kind"), SummaryQuote: f.text("summary_quote"), ReasonQuote: f.text("reason_quote"), ResolvesQuote: f.text("resolves_quote")}
	if !ok || d.SummaryQuote == "" || len(d.SummaryQuote) > 512 || !f.optional("reason_quote", 1024) || !f.optional("resolves_quote", 4096) {
		return nil
	}
	d.Remaining, ok = workArray(f["remaining"], 16, func(v json.RawMessage) (WorkRemaining, bool) {
		r, ok := workObject(v, "quote", "reason_quote")
		w := WorkRemaining{Quote: r.text("quote"), ReasonQuote: r.text("reason_quote")}
		return w, ok && w.Quote != "" && len(w.Quote) <= 4096 && w.ReasonQuote != "" && len(w.ReasonQuote) <= 1024
	})
	if !ok {
		return nil
	}
	switch d.Kind {
	case "completed", "answered":
		if len(d.Remaining) != 0 {
			return nil
		}
	case "deferred", "blocked", "partial":
		if len(d.Remaining) == 0 || d.Kind != "partial" && d.ReasonQuote == "" {
			return nil
		}
	default:
		return nil
	}
	d.Decisions, ok = workArray(f["decisions"], 16, func(v json.RawMessage) (WorkDecision, bool) {
		r, ok := workObject(v, "source", "quote", "tool_call_id", "choice_id")
		w := WorkDecision{Source: r.text("source"), Quote: r.text("quote"), ToolCallID: r.text("tool_call_id"), ChoiceID: r.text("choice_id")}
		return w, ok && w.Quote != "" && (w.Source == "owner_input" && len(r) == 2 || w.Source == "question_answer" && w.ToolCallID != "" && r.optional("choice_id", len(v)))
	})
	if !ok {
		return nil
	}
	d.Evidence, ok = workArray(f["evidence"], 32, func(v json.RawMessage) (WorkEvidence, bool) {
		r, ok := workObject(v, "run_id", "tool_call_id")
		w := WorkEvidence{RunID: r.text("run_id"), ToolCallID: r.text("tool_call_id")}
		return w, ok && w.ToolCallID != "" && r.optional("run_id", len(v))
	})
	if !ok {
		return nil
	}
	return &d
}
