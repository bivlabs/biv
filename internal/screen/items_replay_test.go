package screen

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

func TestRecordedItemsCommitOnce(t *testing.T) {
	t.Setenv("BIV_SCREEN", "")
	t.Setenv("BIV_MOTION", "off")
	for _, tc := range []struct {
		name  string
		count int
	}{
		{"loop-ko", 4}, {"loop-computer-ko", 11},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "..", "core", "protocol", "testdata", "flows", tc.name+".jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			m := New(Options{Language: "ko"}, nil)
			m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
			var state view.State
			var order []p.ItemID
			var committed []string
			reset := false
			for line := range bytes.Lines(raw) {
				var event struct {
					Dir string
					Msg p.Message
				}
				if err := json.Unmarshal(line, &event); err != nil {
					t.Fatal(err)
				}
				if event.Dir != "to_screen" {
					continue
				}
				msg := event.Msg
				switch {
				case msg.ID == "cut":
					var attach p.AttachResult
					if err := json.Unmarshal(msg.Result, &attach); err != nil {
						t.Fatal(err)
					}
					if err := state.Reset(attach); err != nil {
						t.Fatal(err)
					}
				case msg.Kind() == p.KindNotification:
					if err := state.Apply(msg); err != nil {
						t.Fatal(err)
					}
				default:
					continue
				}
				if msg.Method == "item/started" {
					var newItem p.ItemChanged
					if err := json.Unmarshal(msg.Params, &newItem); err != nil {
						t.Fatal(err)
					}
					order = append(order, newItem.Item.ID)
				}
				m.Update(state)
				if !reset && len(m.printQueue) > 0 && len(state.ActiveTurns) == 1 {
					committed = slices.Clone(m.printQueue)
					if _, cmd := m.Update(scrollbackFlushed{}); cmd == nil {
						t.Fatal("first item batch did not flush")
					}
					var snap p.Snapshot
					for _, turn := range state.ActiveTurns {
						for _, id := range state.Order {
							turn.Items = append(turn.Items, state.Items[id])
						}
						snap.Running = append(snap.Running, turn)
					}
					if err := state.Reset(p.AttachResult{Mode: p.AttachSnapshot, Incarnation: state.Incarnation, Seq: state.Seq, Snapshot: &snap}); err != nil {
						t.Fatal(err)
					}
					m.Update(state)
					reset = true
				}
				if msg.Kind() == p.KindNotification {
					if err := state.Apply(msg); err != nil {
						t.Fatal(err)
					}
					m.Update(state)
				}
			}
			if !reset || len(order) != tc.count || len(m.printed) != tc.count {
				t.Fatalf("reset=%t; recorded=%v printed=%v", reset, order, m.printed)
			}
			var want []string
			for _, id := range order {
				i := state.Items[id]
				s := items.Renderer{Evidence: m.frame.Copy.Evidence, Plan: m.frame.Copy.Plan}.Render(i, m.frame.Layout, m.frame.Theme)
				if !m.printed[id] || i.State != p.ItemCompleted || s == "" {
					t.Fatalf("missing final item %s", id)
				}
				want = append(want, s)
			}
			if got := append(committed, m.printQueue...); !slices.Equal(got, want) {
				t.Fatalf("scrollback batch order/count:\ngot  %q\nwant %q", got, want)
			}
			pending := len(m.printQueue) > 0
			if _, cmd := m.Update(scrollbackFlushed{}); (cmd != nil) != pending {
				t.Fatalf("final batch flushed=%t with pending=%t", cmd != nil, pending)
			}
			if _, cmd := m.Update(scrollbackFlushed{}); cmd != nil {
				t.Fatal("duplicate batch after final flush")
			}
		})
	}
}

func TestMessageDeltasAreVisibleBeforeCommit(t *testing.T) {
	t.Setenv("BIV_SCREEN", "")
	m := New(Options{}, nil)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	var state view.State
	for n, event := range []struct{ method, params, visible string }{
		{"item/started", `{"seq":1,"item":{"id":"a","turn":"t","kind":"message","role":"biv","state":"running"}}`, "▍"},
		{"item/delta", `{"seq":2,"turn":"t","item":"a","text":"**봄"}`, "봄"},
		{"item/delta", `{"seq":3,"turn":"t","item":"a","text":"날**"}`, "봄날▍"},
		{"item/completed", `{"seq":4,"item":{"id":"a","turn":"t","kind":"message","role":"biv","state":"completed","text":"**봄날**"}}`, ""},
	} {
		if err := state.Apply(p.Message{Method: event.method, Params: json.RawMessage(event.params)}); err != nil {
			t.Fatal(err)
		}
		m.Update(state)
		live := ansi.Strip(m.View().Content)
		if event.visible != "" {
			if !strings.Contains(live, event.visible) || len(m.printQueue) != 0 {
				t.Fatalf("event %d: %q", n, live)
			}
		} else if strings.ContainsAny(live, "봄▍") || len(m.printQueue) != 1 || strings.TrimSpace(ansi.Strip(m.printQueue[0])) != "봄날" {
			t.Fatalf("did not commit final Markdown: %q, live %q", m.printQueue, live)
		}
	}
}
