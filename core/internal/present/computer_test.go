package present

import (
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

func TestComputerNoticesOnlyInLoop(t *testing.T) {
	for _, tc := range []struct {
		notice protocol.ComputerNotice
		key    phrase
		name   string
	}{
		{protocol.ComputerNotice{Event: "app_answered", Subject: "Notes", Outcome: "deny"}, appDenied, ""},
		{protocol.ComputerNotice{Event: "site_answered", Subject: "https://guide.test", Outcome: "deny"}, siteDenied, ""},
		{protocol.ComputerNotice{Event: "app_refused"}, appRefused, ""}, {protocol.ComputerNotice{Event: "busy"}, computerBusy, ""},
		{protocol.ComputerNotice{Event: "accessibility_opened", Subject: "Ghostty"}, openedAccess, "Ghostty"},
		{protocol.ComputerNotice{Event: "accessibility_opened"}, openedAccess, "?"},
		{protocol.ComputerNotice{Event: "screen_recording_opened", Subject: "Ghostty"}, openedRecording, "Ghostty"},
		{protocol.ComputerNotice{Event: "screen_recording_opened"}, openedRecording, "?"},
		{protocol.ComputerNotice{Event: "permission_timed_out", Subject: "Ghostty"}, settingTimedOut, "Ghostty"},
		{protocol.ComputerNotice{Event: "permission_timed_out"}, settingTimedOut, "?"},
		{protocol.ComputerNotice{Event: "permission_waiting"}, settingWaiting, ""}, {protocol.ComputerNotice{Event: "permission_granted"}, settingGranted, ""},
		{protocol.ComputerNotice{Event: "computer_waiting"}, computerWaiting, ""}, {protocol.ComputerNotice{Event: "computer_unavailable"}, computerUnavailable, ""},
		{protocol.ComputerNotice{Event: "computer_refused", Subject: "multiplexer"}, refusedMultiplexer, ""},
		{protocol.ComputerNotice{Event: "computer_refused", Subject: "remote_login"}, refusedRemote, ""},
		{protocol.ComputerNotice{Event: "computer_refused", Subject: "stop_key"}, refusedStopKey, ""},
		{protocol.ComputerNotice{Event: "computer_refused", Subject: "no_terminal"}, refusedNoTerminal, ""},
		{protocol.ComputerNotice{Event: "computer_refused", Subject: "a_reason_from_later"}, refusedOther, ""},
		{protocol.ComputerNotice{Event: "terminal_restart", Subject: "Terminal"}, terminalRestart, "Terminal"},
		{protocol.ComputerNotice{Event: "terminal_restart"}, terminalRestart, "?"},
		{protocol.ComputerNotice{Event: "handoff_cancelled"}, handoffCancel, ""}, {protocol.ComputerNotice{Event: "handoff_open"}, handoffOpen, ""},
		{protocol.ComputerNotice{Event: "browser_downloaded"}, browserDownloaded, ""}, {protocol.ComputerNotice{Event: "result_opened"}, resultOpened, ""},
	} {
		for lang, words := range map[Lang]*phrases{English: &en, Korean: &ko} {
			for _, version := range []int{0, 1} {
				start := state(core.Running)
				if version == 1 {
					start.Run.Request.Loop.Version = 1
				}
				turn, _, _ := Convert(lang, journal(start, core.Event{Kind: "computer_notice", Computer: &tc.notice}), nil)
				if version == 0 {
					if len(turn.Items) != 0 {
						t.Fatal("non-loop computer item")
					}
					continue
				}
				if len(turn.Items) != 1 {
					t.Fatal(tc.notice, turn.Items)
				}
				i := turn.Items[0]
				if !computerNamedAs(i, words, tc.key, tc.name) || i.Detail.Computer == nil || *i.Detail.Computer != tc.notice || i.State != protocol.ItemCompleted {
					t.Fatal(lang, tc.notice, i)
				}
			}
		}
	}
}

func computerNamedAs(i protocol.Item, words *phrases, key phrase, name string) bool {
	want := words[key]
	if name == "?" {
		name = words[terminalUnknown].Title
	}
	if name != "" {
		want.Next = strings.ReplaceAll(want.Next, "#1", name)
	}
	d := i.Display
	return d == want && !strings.Contains(d.Title+d.Summary+d.Next+d.Doing+d.Done+i.Text, "#1")
}

func TestComputerRetiredQuestionStillReads(t *testing.T) {
	for lang, words := range map[Lang]*phrases{English: &en, Korean: &ko} {
		spec := core.QuestionSpec{Options: []core.QuestionOption{{ID: "allow"}, {ID: "deny"}}}
		spec, d := words.computerQuestion(spec, &protocol.ComputerNotice{Event: "screen_asked"})
		if d != words[screenAsked] || spec.Options[0].Label != words[openSetting].Title || spec.Options[1].Label != words[keepClosed].Title {
			t.Fatal(lang, spec, d)
		}
	}
}

func TestDesktopFailurePreservesRecordAndTranslatesDisplay(t *testing.T) {
	for _, tc := range []struct {
		record string
		key    phrase
	}{
		{"\nTool error: -32001: That window has closed.", windowClosed},
		{"\nTool error: That app is not running.", appNotRunning},
		{`{"tool_error":"-32001: Allow Accessibility access so Biv can use this Mac."}`, accessMissing},
		{"\nTool error: Allow Screen Recording so Biv can see the window.", recordingMissing},
		{"\nTool error: You stopped Biv. It will continue after your next message.", skippedStopped},
	} {
		call := provider.ToolCall{ID: "look", Name: "computer_observe"}
		events := journal(state(core.Running), core.Event{Kind: "tool_started", ToolCall: &call},
			core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: call.ID, IsError: true, Content: tc.record}})
		for lang, words := range map[Lang]*phrases{English: &en, Korean: &ko} {
			turn, _ := checked(t, lang, events)
			item := turn.Items[0]
			if item.State != protocol.ItemFailed || item.Display.Done != words[tc.key].Done || item.Display.Next != words[tc.key].Next || item.Detail.Output != tc.record {
				t.Fatal(lang, item)
			}
		}
	}
}
