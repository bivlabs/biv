package present

import (
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/protocol"
)

var computerWords = map[string]phrase{
	"using": usingComputer, "stopped": computerStopped, "busy": computerBusy,
	"app_refused": appRefused, "permission_waiting": settingWaiting, "permission_granted": settingGranted,
	"accessibility_opened": openedAccess, "screen_recording_opened": openedRecording, "permission_timed_out": settingTimedOut,
	"browser_downloaded": browserDownloaded, "computer_waiting": computerWaiting, "computer_unavailable": computerUnavailable, "terminal_restart": terminalRestart,
	"result_opened": resultOpened, "handoff_finished": handoffDone, "handoff_cancelled": handoffCancel, "handoff_open": handoffOpen,
	"signin_kept": signinKept, "signin_forgotten": signinForgotten, "signin_session": signinSession,
}

var terminalNamed = map[string]bool{"accessibility_opened": true, "screen_recording_opened": true, "permission_timed_out": true, "terminal_restart": true}

func (p *Run) computerNotice(e core.Event) {
	n := e.Computer
	if p.loop == nil || n == nil {
		return
	}
	k, ok := computerWords[n.Event]
	subject := ""
	switch n.Event {
	case "app_answered", "site_answered":
		if n.Outcome != "allow" && n.Outcome != "deny" {
			return
		}
		subject = n.Subject
		if n.Event == "app_answered" {
			k = appAllowed
			if n.Outcome == "deny" {
				k = appDenied
			}
		} else {
			k = siteAllowed
			if n.Outcome == "deny" {
				k = siteDenied
			}
		}
	case "computer_refused":
		switch n.Subject {
		case "multiplexer":
			k = refusedMultiplexer
		case "remote_login":
			k = refusedRemote
		case "stop_key":
			k = refusedStopKey
		case "no_terminal":
			k = refusedNoTerminal
		default:
			k = refusedOther
		}
	case "signin_kept", "signin_forgotten", "signin_session":
		subject = strings.TrimPrefix(n.Subject, "https://")
	default:
		if !ok {
			return
		}
	}
	d := p.words[k]
	if terminalNamed[n.Event] {
		name := n.Subject
		if name == "" {
			name = p.words[terminalUnknown].Title
		}
		d.Next = strings.ReplaceAll(d.Next, "#1", name)
	}
	if n.Event == "signin_session" {
		d.Next, subject = strings.ReplaceAll(d.Next, "#1", subject), ""
	} else if strings.HasPrefix(n.Event, "signin_") {
		d.Doing = subject
	}
	text := prose(d.Title, d.Summary, d.Next)
	if subject != "" {
		text += " · " + subject
	}
	i := p.start(e.Sequence, protocol.Item{Kind: protocol.ItemNotice, Text: text, Display: d, Detail: &protocol.ItemDetail{Computer: n}})
	p.finish(i, protocol.ItemCompleted)
}

func (w *phrases) computerQuestion(spec core.QuestionSpec, n *protocol.ComputerNotice) (core.QuestionSpec, protocol.Display) {
	var title, yes, no phrase
	var next string
	subject := n.Subject
	switch n.Event {
	case "app_asked":
		title, yes, no = appAsked, trustAllow, noPermission
	case "site_asked":
		title, yes, no = siteAsked, trustAllow, noPermission
	case "screen_asked":
		title, yes, no = screenAsked, openSetting, keepClosed
	case "handoff_waiting", "handoff_quit":
		title, yes, no = handoffWaiting, continueWindow, cancelWindow
		next = w[handoffHow].Next
		if n.Event == "handoff_quit" {
			next = w[handoffQuit].Next
		} else if n.Subject != "" {
			title, subject = signinKeepWaiting, strings.TrimPrefix(n.Subject, "https://")
		} else if _, reason, ok := strings.Cut(spec.Prompt, "\n\n"); ok {
			subject = reason
		}
	default:
		return spec, protocol.Display{Title: spec.Title, Doing: spec.Prompt}
	}
	d := w[title]
	d.Doing, d.Next = subject, next
	spec.Title, spec.Prompt = d.Title, prose(d.Summary, d.Next)
	if subject != "" {
		if spec.Prompt != "" {
			spec.Prompt += "\n\n"
		}
		spec.Prompt += subject
	}
	spec.Options = slices.Clone(spec.Options)
	for j, o := range spec.Options {
		switch o.ID {
		case "allow", "continue":
			spec.Options[j].Label = w[yes].Title
		case "deny", "cancel":
			spec.Options[j].Label = w[no].Title
		}
	}
	return spec, d
}

func (w *phrases) computerApproval(n *protocol.ComputerNotice) protocol.Display {
	k := confirmOther
	switch n.Outcome {
	case "send":
		k = confirmSend
	case "pay":
		k = confirmPay
	case "delete":
		k = confirmDelete
	}
	d := w[k]
	d.Doing = w[waitInApp].Doing
	if n.Subject == "browser" {
		d.Doing = w[waitOnSite].Doing
	}
	return d
}
