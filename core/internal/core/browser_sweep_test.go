package core

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/evidence"
)

type sweepAudit struct {
	t       *testing.T
	f       *completionEvidence
	request Request
}

func newSweepAudit(t *testing.T) sweepAudit {
	q := Request{Mode: "work", AllowExec: true, Loop: LoopRequest{Version: 1},
		Browser: &browser.Policy{Modes: []string{"fresh", "dev"}}}
	a := sweepAudit{t, &completionEvidence{}, q}
	a.add(Event{Kind: "brief", Brief: &looprules.Brief{Kind: looprules.Change}})
	return a
}

func (a sweepAudit) add(ev Event) { a.f.observe(a.request, ev, false) }

func (a sweepAudit) open(mode string) {
	a.add(Event{Kind: "browser_action", BrowserAction: &BrowserAction{Action: "open", URL: "http://127.0.0.1:8080/",
		Arguments: json.RawMessage(`{}`), Page: &browser.PageInfo{Mode: mode}}})
}

func (a sweepAudit) write() {
	a.add(Event{Kind: "file_write_finished", File: &FileWriteEvidence{Path: "index.html", Outcome: "applied", After: &evidence.Entry{SHA256: "x"}}})
}

func (a sweepAudit) sweep(check string, sweep bool, totals map[string]int) {
	record := &BrowserCheckRecord{Totals: totals, Pass: len(totals) == 0}
	b := &BrowserAction{Action: check, Arguments: json.RawMessage(`{"sweep":true}`)}
	if !sweep {
		b.Arguments = json.RawMessage(`{}`)
	}
	if check == "layout" {
		b.Layout = record
	} else {
		b.Contrast = record
	}
	a.add(Event{Kind: "browser_action", BrowserAction: b})
}

func (a sweepAudit) gaps(rounds int) ([]looprules.Gap, bool) {
	a.t.Helper()
	a.f.RepairRounds = rounds
	v := a.f.verdict(CompletionAudit{}, false).CompletionVerdict
	var gaps []looprules.Gap
	for _, g := range v.Gaps {
		if strings.HasPrefix(g.Code, "sweep_") {
			gaps = append(gaps, g)
		}
	}
	return gaps, v.Repair
}

func (a sweepAudit) want(want ...looprules.Gap) {
	a.t.Helper()
	if got, _ := a.gaps(0); !slices.Equal(got, want) {
		a.t.Fatalf("sweep gaps %v, want %v", got, want)
	}
}

var sweepUnchecked = looprules.Gap{Code: "sweep_unchecked"}

func TestSweepAskedAfterAChangeToTheRunsOwnPage(t *testing.T) {
	for _, mode := range []string{"dev", "local"} {
		a := newSweepAudit(t)
		a.open(mode)
		a.write()
		a.want(sweepUnchecked)
		if _, repair := a.gaps(0); !repair {
			t.Fatal("an unswept change asks for a repair")
		}
		if _, repair := a.gaps(2); repair {
			t.Fatal("the ask stays within the two repair rounds")
		}
	}
}

func TestSweepAfterTheLastChangeClearsTheAsk(t *testing.T) {
	a := newSweepAudit(t)
	a.open("dev")
	a.write()
	a.sweep("layout", true, nil)
	a.want(sweepUnchecked)
	a.sweep("contrast", false, nil)
	a.want(sweepUnchecked)
	a.sweep("contrast", true, map[string]int{"tiny_text": 3, "small_target": 2, "clipped": 1, "overlap": 4, "undetermined": 1})
	a.want()
}

func TestSweepChangeAfterTheLastSweepAsksAgain(t *testing.T) {
	a := newSweepAudit(t)
	a.open("dev")
	a.write()
	a.sweep("layout", true, nil)
	a.sweep("contrast", true, nil)
	a.want()
	a.write()
	a.want(sweepUnchecked)
}

func TestSweepNeverAskedWithoutAPageOfItsOwn(t *testing.T) {
	for name, setup := range map[string]func(a *sweepAudit){
		"no page":        func(a *sweepAudit) {},
		"reference page": func(a *sweepAudit) { a.open("fresh") },
		"no sweep tools": func(a *sweepAudit) { a.request.AllowExec = false; a.open("dev") },
		"failed open": func(a *sweepAudit) {
			a.add(Event{Kind: "browser_action", BrowserAction: &BrowserAction{Action: "open", Error: "refused", Page: &browser.PageInfo{Mode: "dev"}}})
		},
	} {
		a := newSweepAudit(t)
		setup(&a)
		a.write()
		if got, _ := a.gaps(0); len(got) != 0 {
			t.Fatalf("%s: %v", name, got)
		}
	}
}

func TestSweepFailuresAskForRepairOnlyForTheirKinds(t *testing.T) {
	a := newSweepAudit(t)
	a.open("dev")
	a.write()
	a.sweep("layout", true, map[string]int{"overflow": 1, "unnamed": 2, "tiny_text": 3, "small_target": 2, "clipped": 1, "overlap": 2})
	a.sweep("contrast", true, map[string]int{"low_contrast": 1, "undetermined": 4})
	a.want(looprules.Gap{Code: "sweep_fail", Detail: "low_contrast"}, looprules.Gap{Code: "sweep_fail", Detail: "overflow"},
		looprules.Gap{Code: "sweep_fail", Detail: "unnamed"})
	a.sweep("layout", true, map[string]int{"tiny_text": 3})
	a.want(looprules.Gap{Code: "sweep_fail", Detail: "low_contrast"})
	a.write()
	a.want(sweepUnchecked)
}

func TestSweepIsOfferedOnlyToLoopDevRuns(t *testing.T) {
	offered := func(q Request) map[string]bool {
		out := map[string]bool{}
		for _, d := range browserDefinitions(q) {
			if d.Name == "browser_layout" || d.Name == "browser_contrast" {
				var schema struct {
					Properties map[string]json.RawMessage `json:"properties"`
				}
				if err := json.Unmarshal(d.Parameters, &schema); err != nil {
					t.Fatal(err)
				}
				_, out[d.Name] = schema.Properties["sweep"]
			}
		}
		return out
	}
	q := Request{Mode: "work", AllowExec: true, Browser: &browser.Policy{Modes: []string{"dev"}}}
	if got := offered(q); len(got) != 2 || got["browser_layout"] || got["browser_contrast"] {
		t.Fatalf("non-loop offer: %v", got)
	}
	q.Loop.Version = 1
	if got := offered(q); !got["browser_layout"] || !got["browser_contrast"] {
		t.Fatalf("loop offer: %v", got)
	}
	q.Browser.Modes = []string{"fresh"}
	if got := offered(q); len(got) != 0 {
		t.Fatalf("public-only offer: %v", got)
	}
}

func TestSweepIsRefusedOutsideALoopRunAndWithRefs(t *testing.T) {
	loop := Request{Mode: "work", AllowExec: true, Loop: LoopRequest{Version: 1}, Browser: &browser.Policy{Modes: []string{"dev"}}}
	plain := loop
	plain.Loop.Version = 0
	for name, tc := range map[string]struct {
		q     Request
		input pageCheckInput
	}{"non-loop": {plain, pageCheckInput{Sweep: true}}, "refs": {loop, pageCheckInput{Sweep: true, Refs: []string{"s1e1"}}}} {
		for _, tool := range []string{"browser_layout", "browser_contrast"} {
			var action BrowserAction
			if _, err := pageCheck(t.Context(), runTools{run: Run{ID: "run-1", Request: tc.q}}, tool, tc.input, &action); !errors.Is(err, ErrInvalid) ||
				action.Layout != nil || action.Contrast != nil {
				t.Fatalf("%s %s: %v", name, tool, err)
			}
		}
	}
}
