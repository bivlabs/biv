package present

import (
	"strconv"
	"strings"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/protocol"
)

var trustPrompts = map[string]phrase{
	"project":         askProject,
	"user_hooks":      askHooks,
	"remote":          askRemote,
	"host":            askHost,
	"local":           askLocal,
	"plugin_program":  askPlugin,
	"plugin_services": askServices,
}

func TrustQuestion(lang Lang, n protocol.ExtensionNotice) core.QuestionSpec {
	w := &en
	if lang == Korean {
		w = &ko
	}
	return w.trustSpecFrom(w.trustDisplay(n))
}

func (w *phrases) trustSpecFrom(d protocol.Display) core.QuestionSpec {
	if d.Title == "" {
		return core.QuestionSpec{}
	}
	return core.QuestionSpec{Title: d.Title, Prompt: prose(d.Summary, d.Next), Options: []core.QuestionOption{
		{ID: "allow", Label: w[trustAllow].Title, Description: w[allowHelp].Title},
		{ID: "decline", Label: w[trustDecline].Title, Description: w[declineHelp].Title},
	}}
}

func (w *phrases) trustDisplay(n protocol.ExtensionNotice) protocol.Display {
	key, ok := trustPrompts[n.PromptKind]
	if !ok {
		return protocol.Display{}
	}
	r := strings.NewReplacer("@", strconv.Quote(n.Host), "#", strconv.Quote(n.Name))
	d := w[key]
	d.Title, d.Summary, d.Next = w[trustTitle].Title, r.Replace(d.Summary), r.Replace(d.Next)
	return d
}

var extensionPhrases = map[string]phrase{
	"call_started":         outsideStart,
	"call_finished":        outsideDone,
	"unreachable":          serverDown,
	"sign_in_needed":       signNeeded,
	"signed_in":            signedIn,
	"runner_downloaded":    runnerReady,
	"hook_blocked":         hookBlock,
	"hook_asked":           hookAsk,
	"hook_failed":          hookFail,
	"hook_timeout":         hookTimeout,
	"message":              hookMessage,
	"trust_asked":          trustAsked,
	"trust_answered":       trustAnswered,
	"project_off":          projectOff,
	"unattended_off":       unattendedOff,
	"unattended_question":  unattendedQuestion,
	"unsupported_question": unsupportedQuestion,
}

func extensionTitle(n protocol.ExtensionNotice) phrase {
	if n.Event == "call_finished" && n.Outcome == "failed" {
		return outsideFailed
	}
	if n.Event == "spend_refused" {
		if n.Outcome == "unmeasurable" {
			return spendUnmeasured
		}
		return spendOver
	}
	if k, ok := extensionPhrases[n.Event]; ok {
		return k
	}
	return hookMessage
}

func (w *phrases) extensionText(n protocol.ExtensionNotice) string {
	d := w[extensionTitle(n)]
	parts := []string{prose(d.Title, d.Summary, d.Next)}
	for _, s := range []string{n.Name, n.Tool, n.Version} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " · ")
}

func ExtensionText(n protocol.ExtensionNotice) string { return en.extensionText(n) }

func (p *Run) extensionNotice(e core.Event) {
	if p.loop == nil {
		return
	}
	n := e.Extension
	if n == nil {
		if e.Text == "" {
			return
		}
		n = &protocol.ExtensionNotice{Event: "message"}
	}
	lines := []string{p.words.extensionText(*n)}
	detail := &protocol.ItemDetail{Extension: n}
	switch n.Event {
	case "hook_blocked", "hook_asked", "message":
		if e.Text != "" {
			lines = append(lines, e.Text)
		}
	case "hook_failed", "hook_timeout", "project_off":
		detail.Output = e.Text
	}

	i := p.start(e.Sequence, protocol.Item{Kind: protocol.ItemNotice, Text: strings.Join(lines, "\n"), Display: p.words[extensionTitle(*n)], Detail: detail})
	p.finish(i, protocol.ItemCompleted)
}
