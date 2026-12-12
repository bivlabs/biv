package rpc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestItemTimesWire(t *testing.T) {
	f := engineView(t, viewModel{complete: func(_ context.Context, _ func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "fixture"}, nil
	}})
	watch := f.dial(t, nil)
	watch.attach(t, p.AttachParams{})
	run := f.submit(t, "fixture", "note")
	var head p.ItemChanged
	for head.Item.ID == "" {
		m := watch.recv(t)
		if m.Method == "item/started" {
			if err := json.Unmarshal(m.Params, &head); err != nil {
				t.Fatal(err)
			}
		}
	}
	client := f.dial(t, nil)
	client.send(t, "times", p.ItemTimesMethod, p.ItemTimesParams{Thread: p.ThreadID(run.SessionID), Items: []p.ItemID{head.Item.ID}})
	m := client.recv(t)
	var got p.ItemTimesResult
	if m.ID != "times" || m.Error != nil || json.Unmarshal(m.Result, &got) != nil || len(got.Times) != 1 || got.Times[0].Item != head.Item.ID || got.Times[0].At.IsZero() {
		t.Fatalf("item times reply: %+v, %s", m.Error, m.Result)
	}
}
