package rpc_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	p "github.com/bivlabs/biv/core/protocol"
)

type flowAliases struct {
	forward, reverse map[string]string
	seqOffset        int64
	initialCut       bool
	revision         map[json.Number]json.Number
}

func (a *flowAliases) bind(want, got string) error {
	if got == "" {
		return fmt.Errorf("empty value for %q", want)
	}
	if v, ok := a.forward[want]; ok && v != got {
		return fmt.Errorf("%q already bound to %q, not %q", want, v, got)
	}
	if v, ok := a.reverse[got]; ok && v != want {
		return fmt.Errorf("%q aliases both %q and %q", got, v, want)
	}
	a.forward[want], a.reverse[got] = got, want
	return nil
}

func (a *flowAliases) compare(t *testing.T, at, key string, want, got any) {
	t.Helper()
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			t.Errorf("%s: want object, got %v", at, got)
			return
		}
		for _, k := range slices.Sorted(maps.Keys(w)) {
			if v, ok := g[k]; ok {
				a.compare(t, at+"."+k, k, w[k], v)
			} else {
				t.Errorf("%s: missing %s (want %v)", at, k, w[k])
			}
		}
		for k := range g {
			if _, ok := w[k]; !ok {
				t.Errorf("%s: unexpected field %s = %v", at, k, g[k])
			}
		}
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			t.Errorf("%s: want %v, got %v", at, want, got)
			return
		}
		for i := range w {
			a.compare(t, fmt.Sprintf("%s[%d]", at, i), key, w[i], g[i])
		}
	case string:
		if key == "output" && strings.HasPrefix(w, "{") && json.Valid([]byte(w)) {
			g, ok := got.(string)
			if !ok || !json.Valid([]byte(g)) {
				t.Fatalf("%s: want JSON tool receipt, got %v", at, got)
			}
			a.compare(t, at, "", payload(t, []byte(w)), payload(t, []byte(g)))
			return
		}
		if key == "version" && strings.HasSuffix(at, ".engine.version") {
			g, _ := got.(string)
			if err := a.bind(w, g); err != nil {
				t.Errorf("%s: %v", at, err)
			}
			return
		}
		switch key {
		case "incarnation", "id", "turn", "item", "thread", "created_at", "updated_at", "started_at", "ended_at", "sha256", "question_id", "request_id":
			if key == "id" && strings.Contains(at, ".choices[") {
				break
			}
			g, _ := got.(string)
			if err := a.bind(w, g); err != nil {
				t.Errorf("%s: %v", at, err)
			}
			return
		}
		if v, ok := a.forward[w]; key == "workspace" && ok {
			want = v
		}
		if got != want {
			t.Errorf("%s: want %q, got %q", at, want, got)
		}
	case json.Number:
		if key == "revision" || key == "requested_sequence" {
			g, ok := got.(json.Number)
			if !ok || g == "0" {
				t.Fatalf("%s: invalid gate revision %v", at, got)
			}
			if a.revision == nil {
				a.revision = map[json.Number]json.Number{}
			}
			for k, v := range a.revision {
				if (k == w) != (v == g) {
					t.Fatalf("%s: inconsistent gate revision %v -> %v", at, w, g)
				}
			}
			a.revision[w] = g
			return
		}
		if key == "seq" || key == "seq_from" || key == "from" {
			g, ok := got.(json.Number)
			n, err := w.Int64()
			m, err2 := g.Int64()
			if !ok || err != nil || err2 != nil {
				t.Fatalf("%s: invalid sequence %v / %v", at, w, got)
			}
			if !a.initialCut {
				a.seqOffset, a.initialCut = m-n, true
			}
			if m-n != a.seqOffset {
				t.Errorf("%s: seq %d, want %d", at, m, n+a.seqOffset)
			}
			return
		}
		if !reflect.DeepEqual(w, got) {
			t.Errorf("%s: want %v, got %v", at, w, got)
		}
	default:
		if !reflect.DeepEqual(want, got) {
			t.Errorf("%s: want %v, got %v", at, want, got)
		}
	}
}

func payload(t *testing.T, b []byte) any {
	t.Helper()
	var out any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRecordedStartToEnd(t *testing.T) {
	r := newRecording(t, serveRecording(t, &guideBackend{}))
	if err := os.WriteFile(filepath.Join(r.ws, "README.md"), []byte("Guide\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var answer p.Item
	r.after = func(_ flowStep, got p.Message) {
		if got.Method == "item/completed" {
			var change p.ItemChanged
			if err := json.Unmarshal(got.Params, &change); err != nil {
				t.Fatal(err)
			}
			if change.Item.Role == p.RoleBiv {
				answer = change.Item
			}
		}
	}
	r.run(t, "start-to-end")
	runs := r.engine.List()
	if len(runs) != 1 || string(runs[0].ID) != string(answer.Turn) || answer.Text == "" {
		t.Fatalf("unexpected admissions or final answer: %d runs, %+v", len(runs), answer)
	}
	c := r.dial(t)
	c.initialize(t, r.issued.Token, p.Version)
	h := reply[p.ThreadReadResult](t, c, "history", "thread/read", p.ThreadReadParams{Thread: p.ThreadID(runs[0].SessionID)})
	if len(h.Turns) != 1 || len(h.Turns[0].Items) == 0 || !reflect.DeepEqual(h.Turns[0].Items[len(h.Turns[0].Items)-1], answer) {
		t.Fatal("journal history did not reproduce the completed answer")
	}
}
