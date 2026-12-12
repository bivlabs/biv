package screen

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/charmbracelet/x/ansi"
)

func assertTimeRequests(t *testing.T, calls <-chan p.Message, requested []p.Item) {
	t.Helper()
	for batch := range slices.Chunk(requested, 256) {
		if len(calls) == 0 {
			t.Fatal("missing item times request")
		}
		msg := <-calls
		var q p.ItemTimesParams
		if msg.Method != p.ItemTimesMethod || json.Unmarshal(msg.Params, &q) != nil || q.Thread != "fixture" || len(q.Items) != len(batch) {
			t.Fatalf("unexpected request: %s %s", msg.Method, msg.Params)
		}
		for k, item := range batch {
			if q.Items[k] != item.ID {
				t.Fatalf("request[%d] = %s, want %s", k, q.Items[k], item.ID)
			}
		}
	}
	if len(calls) != 0 {
		t.Fatalf("unexpected extra request: %s", (<-calls).Method)
	}
}

func TestFoldItemTimeBatches(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("NO_COLOR", "1")
	for _, tc := range []struct {
		name                  string
		n, failAt, code, sent int
	}{
		{"257", 257, -1, 0, 257},
		{"middle-failure", 513, 1, p.CodeInternal, 513},
		{"older-engine", 257, 0, p.CodeMethodNotFound, 256},
		{"method-removed", 513, 1, p.CodeMethodNotFound, 512},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := make([]p.Item, tc.n)
			base := time.Date(2025, 1, 14, 9, 0, 0, 0, time.Local)
			recorded := make(map[p.ItemID]time.Time)
			for k := range items {
				i := fileEdits("en")[0]
				i.ID = p.ItemID(fmt.Sprintf("step-%04d", k))
				i.Display.Done = string(i.ID)
				items[k] = i
				recorded[i.ID] = base.Add(time.Duration(k) * time.Second).UTC()
			}
			n := 0
			c, calls := detailPeerWithTimes(t, nil, func(q p.ItemTimesParams) (p.ItemTimesResult, *p.Error) {
				batch := n
				n++
				if batch == tc.failAt {
					return p.ItemTimesResult{}, &p.Error{Code: tc.code, Message: "fixture"}
				}
				var result p.ItemTimesResult
				for _, id := range slices.Backward(q.Items) {
					result.Times = append(result.Times, p.ItemTime{Item: id, At: recorded[id]})
				}
				return result, nil
			}, false)
			m := New(Options{Connection: c, Language: "en", Workspace: t.TempDir()}, nil)
			m.accounts.checked = true
			m.Update(tea.WindowSizeMsg{Width: 80, Height: 36})
			state := detailState(items...)
			state.TurnThreads = map[p.TurnID]p.ThreadID{"turn": "fixture"}
			m.Update(state)
			cmd := press(m, 'o', true)
			if cmd == nil {
				t.Fatal("missing detail request")
			}
			m.Update(cmd())
			assertTimeRequests(t, calls, items[:tc.sent])
			if m.detail.loaded.failed || m.detail.loaded.owner != m.detail {
				t.Fatal("failed or stale detail load")
			}
			var headings []string
			for _, row := range m.detail.rows {
				if row = ansi.Strip(row); strings.Contains(row, "step-") {
					headings = append(headings, row)
				}
			}
			if len(headings) != len(items) {
				t.Fatalf("%d headings, want %d", len(headings), len(items))
			}
			for k, i := range items {
				want := string(i.ID)
				if tc.code != p.CodeMethodNotFound && k/256 != tc.failAt {
					want = recorded[i.ID].Local().Format(time.TimeOnly) + "  " + want
				}
				if got := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(headings[k]), "▸")); got != want {
					t.Fatalf("heading[%d] = %q, want %q", k, got, want)
				}
			}
		})
	}
}
