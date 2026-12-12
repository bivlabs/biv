package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
)

func TestStyleIsOfferedToLoopRunsOnEveryPage(t *testing.T) {
	offered := func(q Request) bool {
		for _, d := range browserDefinitions(q) {
			if d.Name == "browser_style" {
				if string(d.Parameters) != `{"type":"object","properties":{},"additionalProperties":false}` {
					t.Fatalf("parameters %s", d.Parameters)
				}
				return true
			}
		}
		return false
	}
	for _, modes := range [][]string{{"fresh"}, {"local"}, {"dev"}, {"search", "fresh", "local", "dev"}} {
		q := Request{Mode: "work", AllowExec: true, Browser: &browser.Policy{Modes: modes}}
		if offered(q) {
			t.Fatalf("non-loop %v offered browser_style", modes)
		}
		q.Loop.Version = 1
		if !offered(q) {
			t.Fatalf("loop %v not offered browser_style", modes)
		}
		q.Unattended = true
		if !offered(q) {
			t.Fatalf("unattended loop %v not offered browser_style", modes)
		}
	}
	if offered(Request{Mode: "work", Loop: LoopRequest{Version: 1}, Browser: &browser.Policy{Modes: []string{"search"}}}) {
		t.Fatal("offered without a page")
	}
}

func TestStyleIsRefusedOutsideALoopRunAndWithArguments(t *testing.T) {
	loop := Request{Mode: "work", Loop: LoopRequest{Version: 1}, Browser: &browser.Policy{Modes: []string{"fresh"}}}
	plain := loop
	plain.Loop.Version = 0
	for name, tc := range map[string]struct {
		q     Request
		input pageCheckInput
	}{"non-loop": {plain, pageCheckInput{}}, "refs": {loop, pageCheckInput{Refs: []string{"s1e1"}}}, "sweep": {loop, pageCheckInput{Sweep: true}}} {
		var action BrowserAction
		if _, err := pageCheck(t.Context(), runTools{run: Run{ID: "run-1", Request: tc.q}}, "browser_style", tc.input, &action); !errors.Is(err, ErrInvalid) ||
			action.Style != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestStyleRecordKeepsTheJournalShape(t *testing.T) {
	keys := func(data []byte) []string {
		var out []string
		d := json.NewDecoder(bytes.NewReader(data))
		if _, err := d.Token(); err != nil {
			t.Fatal(err)
		}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, key.(string))
			var skip json.RawMessage
			if err := d.Decode(&skip); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	old := []byte(`{"tool_call_id":"c","caller":"work","action":"motion","arguments":{},"contrast":{"checked":1,"totals":{},"pass":true,"sha256":"x"},` +
		`"motion":{"frames":["f"],"interval_ms":250,"moving":true,"distinct_frames":2,"sheet":{"id":"img"}},"at":"0001-01-01T00:00:00Z","elapsed_ms":3}`)
	var action BrowserAction
	if err := json.Unmarshal(old, &action); err != nil || action.Motion == nil || !action.Motion.Moving {
		t.Fatalf("old record %+v: %v", action.Motion, err)
	}
	again, err := json.Marshal(action)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"tool_call_id", "caller", "action", "arguments", "contrast", "motion", "at", "elapsed_ms"}
	if got := keys(again); !slices.Equal(got, want) {
		t.Fatalf("keys %v", got)
	}
	action.Motion, action.Style = nil, &BrowserCheckRecord{Checked: 3, Totals: map[string]int{"fonts": 1}, Pass: true, SHA256: "y"}
	styled, err := json.Marshal(action)
	if err != nil {
		t.Fatal(err)
	}
	want = []string{"tool_call_id", "caller", "action", "arguments", "contrast", "style", "at", "elapsed_ms"}
	if got := keys(styled); !slices.Equal(got, want) {
		t.Fatalf("keys %v", got)
	}
}
