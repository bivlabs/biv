package core

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/artifactcheck"
	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/evidence"
)

type keyboardAudit struct {
	t *testing.T
	f *completionEvidence
}

func newKeyboardAudit(t *testing.T) keyboardAudit {
	c := artifactcheck.Criterion{ID: "saved", Kind: "page", Target: "entry.html", Selector: "Send", Expected: "entry"}
	a := keyboardAudit{t, &completionEvidence{}}
	a.add(Event{Kind: "brief", Brief: &looprules.Brief{Kind: looprules.Change, FinishIDs: []string{c.ID}, Checks: []artifactcheck.Criterion{c}}})
	return a
}

func (a keyboardAudit) add(ev Event) { a.f.observe(Request{Loop: LoopRequest{Version: 1}}, ev, false) }

func (a keyboardAudit) page(action, args string, act *BrowserActRecord) {
	b := &BrowserAction{Action: action, URL: "http://127.0.0.1:8080/entry.html", Arguments: json.RawMessage(args), Act: act}
	if action == "open" {
		b.Page = &browser.PageInfo{View: browser.Sizes["desktop"]}
		if strings.Contains(args, "mobile") {
			b.Page.View = browser.Sizes["mobile"]
		}
	}
	if act != nil {
		b.Target = &browser.Target{Role: "button", Name: "Send"}
	}
	a.add(Event{Kind: "browser_action", BrowserAction: b})
}

func (a keyboardAudit) click() {
	a.page("act", `{"action":"click","ref":"s1e2"}`, &BrowserActRecord{Action: "click", Settled: true})
}

func (a keyboardAudit) keyboard(pass bool) {
	a.page("act", `{"action":"keyboard","ref":"s1e2"}`, &BrowserActRecord{Action: "keyboard", Settled: true,
		Keyboard: &browser.KeyboardResult{Reached: pass, Pass: pass}})
}

func (a keyboardAudit) write() {
	a.add(Event{Kind: "file_write_finished", File: &FileWriteEvidence{Path: "entry.html", Outcome: "applied", After: &evidence.Entry{SHA256: "x"}}})
}

func (a keyboardAudit) gaps(rounds int) ([]looprules.Gap, bool) {
	a.t.Helper()
	a.f.RepairRounds = rounds
	v := a.f.verdict(CompletionAudit{}, false).CompletionVerdict
	var gaps []looprules.Gap
	for _, g := range v.Gaps {
		if strings.HasPrefix(g.Code, "keyboard_") {
			gaps = append(gaps, g)
		}
	}
	return gaps, v.Repair
}

func (a keyboardAudit) want(want ...looprules.Gap) {
	a.t.Helper()
	if got, _ := a.gaps(0); !slices.Equal(got, want) {
		a.t.Fatalf("keyboard gaps %v, want %v", got, want)
	}
}

var (
	keyboardUnchecked = looprules.Gap{Code: "keyboard_unchecked", Detail: "Send"}
	keyboardFailed    = looprules.Gap{Code: "keyboard_fail", Detail: "Send"}
)

func TestKeyboardUncheckedForAPromisedButtonWithoutATry(t *testing.T) {
	a := newKeyboardAudit(t)
	a.write()
	a.page("open", `{"url":"http://127.0.0.1:8080/entry.html"}`, nil)
	a.want()
	a.click()
	a.want(keyboardUnchecked)
	if gaps, repair := a.gaps(2); !slices.Equal(gaps, []looprules.Gap{keyboardUnchecked}) || repair {
		t.Fatalf("past the repair limit: %v repair=%v", gaps, repair)
	}
	if _, repair := a.gaps(1); !repair {
		t.Fatal("within the repair limit the gap asks for a repair")
	}
}

func TestKeyboardResultAfterTheLastWriteClearsTheAsk(t *testing.T) {
	for _, pass := range []bool{true, false} {
		a := newKeyboardAudit(t)
		a.page("open", `{}`, nil)
		a.click()
		a.keyboard(pass)
		if pass {
			a.want()
		} else {
			a.want(keyboardFailed)
		}
	}
}

func TestKeyboardMobileCheckNeverAsks(t *testing.T) {
	a := newKeyboardAudit(t)
	a.page("open", `{"size":"mobile"}`, nil)
	a.click()
	a.want()
	a.page("open", `{}`, nil)
	a.page("screenshot", `{"kind":"viewport","size":"mobile"}`, nil)
	a.click()
	a.want()
	a.page("screenshot", `{"kind":"viewport","size":"desktop"}`, nil)
	a.click()
	a.want(keyboardUnchecked)
}

func TestKeyboardWriteAfterAPassAsksAgain(t *testing.T) {
	a := newKeyboardAudit(t)
	a.page("open", `{}`, nil)
	a.click()
	a.keyboard(true)
	a.want()
	a.write()
	a.want(keyboardUnchecked)
	a.keyboard(false)
	a.want(keyboardFailed)
	a.add(Event{Kind: "command_finished", Command: &CommandEvidence{}})
	a.want(keyboardUnchecked)
}

func TestKeyboardPassedNamesTheControlUntilAWrite(t *testing.T) {
	a := newKeyboardAudit(t)
	passed := func() []string { return a.f.verdict(CompletionAudit{}, false).CompletionVerdict.KeyboardPassed }
	a.page("open", `{}`, nil)
	a.keyboard(true)
	if got := passed(); !slices.Equal(got, []string{"Send"}) {
		t.Fatalf("passed after a passing try: %v", got)
	}
	a.want()
	a.write()
	if got := passed(); got != nil {
		t.Fatalf("passed after a write: %v", got)
	}
	a.keyboard(false)
	if got := passed(); got != nil {
		t.Fatalf("passed after a failed try: %v", got)
	}
	a.want(keyboardFailed)
}

func TestKeyboardPassWorksAPromisedControl(t *testing.T) {
	act := func(action string, k *browser.KeyboardResult) *BrowserAction {
		return &BrowserAction{Action: "act", Target: &browser.Target{Name: "Send"}, Act: &BrowserActRecord{Action: action, Settled: true, Keyboard: k}}
	}
	if !promiseActivation(act("keyboard", &browser.KeyboardResult{Pass: true}), false) ||
		promiseActivation(act("keyboard", &browser.KeyboardResult{Reached: true}), false) ||
		!promiseActivation(act("click", nil), false) || promiseActivation(act("type", nil), false) || !promiseActivation(act("type", nil), true) {
		t.Fatal("activation rule")
	}
}

func TestKeyboardRecordKeepsTheResultWithoutPageText(t *testing.T) {
	acted := browser.ActResult{Action: "keyboard", Ref: "s1e2", Settled: true,
		Keyboard: &browser.KeyboardResult{Reached: true, Presses: 2, Limit: 8, Pass: true, Path: []string{"a \"Docs\"", "button \"Send\""}}}
	record := actRecord(acted)
	if record.Keyboard == nil || record.Keyboard.Presses != 2 || !record.Keyboard.Pass || record.Keyboard.Path != nil || len(acted.Keyboard.Path) != 2 {
		t.Fatalf("record %+v from %+v", record.Keyboard, acted.Keyboard)
	}
	plain, err := json.Marshal(actRecord(browser.ActResult{Action: "click"}))
	if err != nil || bytes.Contains(plain, []byte("keyboard")) {
		t.Fatalf("other acts keep their record bytes: %s, %v", plain, err)
	}
}

func TestKeyboardIsOfferedOnlyToLoopDevRuns(t *testing.T) {
	enum := func(q Request) []string {
		for _, d := range browserDefinitions(q) {
			if d.Name == "browser_act" {
				var schema struct {
					Properties struct {
						Action struct {
							Enum []string `json:"enum"`
						} `json:"action"`
					} `json:"properties"`
				}
				if err := json.Unmarshal(d.Parameters, &schema); err != nil {
					t.Fatal(err)
				}
				return schema.Properties.Action.Enum
			}
		}
		return nil
	}
	q := Request{Mode: "work", AllowExec: true, Browser: &browser.Policy{Modes: []string{"dev"}}}
	if got := enum(q); slices.Contains(got, "keyboard") || len(got) == 0 {
		t.Fatalf("non-loop offer: %v", got)
	}
	q.Loop.Version = 1
	if got := enum(q); !slices.Contains(got, "keyboard") {
		t.Fatalf("loop offer: %v", got)
	}
	q.Browser.Modes = []string{"fresh", "dev"}
	if got := enum(q); !slices.Contains(got, "keyboard") || !slices.Contains(got, "dialog_accept") {
		t.Fatalf("loop offer with public pages: %v", got)
	}
	q.Browser.Modes = []string{"fresh"}
	if got := enum(q); slices.Contains(got, "keyboard") {
		t.Fatalf("public-only offer: %v", got)
	}
}
