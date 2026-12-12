package protocolschema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/protocol"
)

const flowDir = "../../protocol/testdata/flows"

type flowLine struct {
	Conn  string          `json:"conn"`
	Event string          `json:"event"`
	Dir   string          `json:"dir"`
	Msg   json.RawMessage `json:"msg"`
	Note  string          `json:"note"`
}

func TestFlows(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(flowDir, "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, path := range files {
		name := strings.TrimSuffix(filepath.Base(path), ".jsonl")
		got[name] = true
		t.Run(name, func(t *testing.T) {
			readFlow(t, path, func(flowLine, protocol.Message) {})
		})
	}
	for _, name := range []string{"start-to-end", "approval", "question", "resume", "slow-client", "error"} {
		if !got[name] {
			t.Errorf("missing required recording %s.jsonl", name)
		}
	}
}

func readFlow(t *testing.T, path string, visit func(flowLine, protocol.Message)) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 {
		t.Fatalf("%s: empty recording", path)
	}
	conns := map[string]*replayConn{}
	winners := flowWinners{}
	type span struct {
		incarnation string
		first, last uint64
	}
	history := map[span]protocol.Message{}
	heads := map[string]uint64{}
	var n int
	for line := range bytes.Lines(data) {
		n++
		var row flowLine
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&row); err != nil || !json.Valid(line) || row.Conn == "" {
			t.Fatalf("%s:%d: invalid recording line", filepath.Base(path), n)
		}
		c := conns[row.Conn]
		if c == nil {
			c = &replayConn{winners: winners}
			conns[row.Conn] = c
		}
		at := fmt.Sprintf("%s:%d conn %s", filepath.Base(path), n, row.Conn)
		if row.Event != "" {
			if row.Dir != "" || row.Msg != nil {
				t.Fatalf("%s: event mixed with message", at)
			}
			if err := c.event(row.Event); err != nil {
				t.Fatalf("%s: %v", at, err)
			}
			continue
		}
		m, fault := protocol.Decode(row.Msg)
		if fault != nil {
			t.Fatalf("%s: %v", at, fault)
		}
		if m.Error != nil {
			var envelope struct{ Error json.RawMessage }
			if err := json.Unmarshal(row.Msg, &envelope); err != nil {
				t.Fatal(err)
			}
			if err := validatePayload("error", envelope.Error); err != nil {
				t.Fatalf("%s: %v", at, err)
			}
		}
		cursor := c.seq
		if err := c.message(row.Dir, m, heads[c.incarnation]); err != nil {
			t.Fatalf("%s: %v", at, err)
		}
		if row.Dir == "to_screen" && m.Kind() == protocol.KindNotification {
			key := span{c.incarnation, cursor + 1, c.seq}
			if prev, ok := history[key]; ok && (prev.Method != m.Method || !sameJSON(t, prev.Params, m.Params)) {
				t.Fatalf("%s: seq %d..%d disagrees with earlier delivery", at, key.first, key.last)
			}
			history[key] = m
		}
		if c.attached {
			heads[c.incarnation] = max(heads[c.incarnation], c.seq)
		}
		visit(row, m)
	}
	for name, c := range conns {
		if err := c.finished(); err != nil {
			t.Fatalf("%s:EOF conn %s: %v", filepath.Base(path), name, err)
		}
	}
}

func sameJSON(t *testing.T, a, b json.RawMessage) bool {
	t.Helper()
	value := func(data json.RawMessage) any {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	return reflect.DeepEqual(value(a), value(b))
}

func TestSlowScreenPreservesText(t *testing.T) {
	type stream struct {
		start  protocol.ItemChanged
		done   protocol.ItemChanged
		chunks []protocol.ItemDelta
	}
	screens := map[string]*stream{"f": {}, "s": {}}
	readFlow(t, filepath.Join(flowDir, "slow-client.jsonl"), func(row flowLine, m protocol.Message) {
		s := screens[row.Conn]
		if s == nil {
			t.Fatalf("unexpected screen %q", row.Conn)
		}
		switch m.Method {
		case "item/started":
			if err := json.Unmarshal(m.Params, &s.start); err != nil {
				t.Fatal(err)
			}
		case "item/delta":
			var d protocol.ItemDelta
			if err := json.Unmarshal(m.Params, &d); err != nil {
				t.Fatal(err)
			}
			s.chunks = append(s.chunks, d)
		case "item/completed":
			if err := json.Unmarshal(m.Params, &s.done); err != nil {
				t.Fatal(err)
			}
		}
	})
	fast, slow := screens["f"], screens["s"]
	item := fast.done.Item
	if item.Text == "" || !reflect.DeepEqual(fast.done, slow.done) || len(slow.chunks) >= len(fast.chunks) {
		t.Fatal("both screens must receive the same complete item, with fewer deltas on s")
	}
	remaining := fast.chunks
	var whole strings.Builder
	if !reflect.DeepEqual(fast.start, slow.start) || fast.start.Item.ID != item.ID || fast.start.Item.Turn != item.Turn {
		t.Fatal("both screens must start with the same item and text")
	}
	whole.WriteString(fast.start.Item.Text)
	for _, merged := range slow.chunks {
		if len(remaining) == 0 || merged.SeqFrom != remaining[0].Seq || merged.Item != item.ID || merged.Turn != item.Turn {
			t.Fatalf("range %d..%d does not start at the next fast delta for %s", merged.SeqFrom, merged.Seq, item.ID)
		}
		var part strings.Builder
		var last uint64
		for len(remaining) > 0 && remaining[0].Seq <= merged.Seq {
			d := remaining[0]
			if d.SeqFrom != 0 || d.Item != item.ID || d.Turn != item.Turn {
				t.Fatalf("fast seq %d is not a single delta for %s", d.Seq, item.ID)
			}
			part.WriteString(d.Text)
			last, remaining = d.Seq, remaining[1:]
		}
		if last != merged.Seq || part.String() != merged.Text {
			t.Fatalf("slow range %d..%d: got %q, fast through %d gave %q", merged.SeqFrom, merged.Seq, merged.Text, last, part.String())
		}
		whole.WriteString(merged.Text)
	}
	if len(remaining) != 0 || whole.String() != item.Text {
		t.Fatalf("unmerged fast deltas: %d; accumulated %q, completed %q", len(remaining), whole.String(), item.Text)
	}
}
