package present

import (
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/protocol"
)

func TestSigninWordsNameTheSite(t *testing.T) {
	const origin, host = "https://www.one.test", "www.one.test"
	for lang, words := range map[Lang]*phrases{English: &en, Korean: &ko} {
		for _, tc := range []struct {
			event string
			key   phrase
		}{{"signin_kept", signinKept}, {"signin_forgotten", signinForgotten}, {"signin_session", signinSession}} {
			start := state(core.Running)
			start.Run.Request.Loop.Version = 1
			n := protocol.ComputerNotice{Event: tc.event, Subject: origin}
			turn, _, _ := Convert(lang, journal(start, core.Event{Kind: "computer_notice", Computer: &n}), nil)
			if len(turn.Items) != 1 {
				t.Fatal(lang, tc.event, turn.Items)
			}
			d := turn.Items[0].Display
			if d.Title != words[tc.key].Title || CheckDisplay(d) != nil || CheckDisplayWidth(d) != nil {
				t.Fatal(lang, tc.event, d)
			}
			named := d.Doing == host
			if tc.event == "signin_session" {
				named = d.Doing == "" && strings.Contains(d.Next, host) && !strings.Contains(d.Next, "#1")
			}
			if !named {
				t.Fatal(lang, tc.event, d)
			}
		}
		spec := core.QuestionSpec{Title: "Biv browser sign-in", Prompt: "Finish signing in.\n\nKeep it.", Required: true,
			Options: []core.QuestionOption{{ID: "continue", Label: "Continue"}, {ID: "cancel", Label: "Cancel"}}}
		for subject, key := range map[string]phrase{origin: signinKeepWaiting, "": handoffWaiting} {
			_, d := words.computerQuestion(spec, &protocol.ComputerNotice{Event: "handoff_waiting", Subject: subject})
			if d.Title != words[key].Title || subject != "" && d.Doing != host || CheckDisplayWidth(d) != nil {
				t.Fatal(lang, subject, d)
			}
		}
	}
}
