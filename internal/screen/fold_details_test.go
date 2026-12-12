package screen

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

func TestFoldDetailsPreserveMemberEvidence(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")

	t.Run("folds", func(t *testing.T) {
		c, calls := detailPeerWithTimes(t, nil, func(q p.ItemTimesParams) (p.ItemTimesResult, *p.Error) {
			var reply p.ItemTimesResult
			took := [...]int64{400, 75000, 0}
			for k, id := range q.Items {
				at := time.Date(2025, 1, 14, 12, 0, k, 0, time.Local)
				reply.Times = append(reply.Times, p.ItemTime{Item: id, At: at.UTC(), DurationMS: took[k]})
			}
			return reply, nil
		}, false)
		m := New(Options{Connection: c, Language: "en", Workspace: t.TempDir()}, nil)
		m.accounts.checked = true
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 36})
		pathless := func(id p.ItemID, command string) p.Item {
			return p.Item{ID: id, Turn: "turn", Kind: p.ItemTool, State: p.ItemCompleted,
				Display: p.Display{Done: "Checked settings"}, Detail: &p.ItemDetail{Tool: "run_command", Command: command}}
		}
		groups := []struct {
			name  string
			items []p.Item
		}{
			{"file", fileEdits("en")[:2]},
			{"pathless", []p.Item{pathless("c1", "check light"), pathless("c2", "check dark")}},
			{"browser", checkTrial(t, "en")[13:]},
		}
		var state view.State
		var heads []p.ItemID
		for _, group := range groups {
			heads = append(heads, group.items[0].ID)
			for _, item := range group.items {
				params, err := json.Marshal(p.ItemChanged{Change: p.Change{Seq: state.Seq + 1}, Item: item})
				if err != nil {
					t.Fatal(err)
				}
				if err := state.Apply(p.Message{Method: "item/completed", Params: params}); err != nil {
					t.Fatal(err)
				}
				state.TurnThreads[item.Turn] = "fixture"
				m.Update(state)
			}
		}
		if got := m.visible(); !slices.Equal(got, heads) {
			t.Fatalf("visible heads: got %v, want %v", got, heads)
		}
		for _, group := range slices.Backward(groups) {
			cmd := press(m, 'o', true)
			if cmd == nil || m.detail == nil {
				t.Fatalf("%s: missing detail load", group.name)
			}
			m.Update(cmd())
			assertTimeRequests(t, calls, group.items)
			got := append([]p.Item{m.detail.item}, m.detail.members...)
			if len(got) != len(group.items) {
				t.Fatalf("%s: got %d members, want %d", group.name, len(got), len(group.items))
			}
			for k, want := range group.items {
				if got[k].ID != want.ID || !reflect.DeepEqual(got[k].Detail, want.Detail) {
					t.Fatalf("%s[%d]: got %s %+v, want %s %+v", group.name, k, got[k].ID, got[k].Detail, want.ID, want.Detail)
				}
			}
			checkGolden(t, "folded-details-"+group.name+"-en-80x36", ansi.Strip(m.View().Content))
			press(m, tea.KeyEscape, false)
			press(m, tea.KeyUp, false)
		}
		if len(calls) != 0 {
			t.Fatalf("unexpected outgoing request: %s", (<-calls).Method)
		}
	})

	t.Run("turn-boundary", func(t *testing.T) {
		m := New(Options{Workspace: t.TempDir()}, nil)
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 36})
		a, b := fileEdits("en")[0], fileEdits("en")[1]
		b.Turn = "next-turn"
		m.Update(detailState(a, b))
		checkSeparateRows(t, m, a, b)
	})
}
