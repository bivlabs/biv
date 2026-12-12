package rpc

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func reopenFixture(t *testing.T) (screenFixture, *core.Engine, control.SetupResult, string) {
	t.Helper()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := core.Config{Directory: t.TempDir(), Credentials: attendanceCredentials(t), Backends: map[provider.Name]provider.Backend{
		provider.OpenAI: viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
			return provider.Turn{Text: "ok"}, nil
		}},
	}}
	f, e, _ := durableScreen(t, newScreens(t), cfg)
	if _, err := e.Roster.SetDefault(t.Context(), &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
		t.Fatal(err)
	}
	return f, e, setupDecisionKeys(t, f, "screen"), ws
}

func reopenScreen(t *testing.T, f screenFixture, keys control.SetupResult, ws string) viewPeer {
	t.Helper()
	task := decisionPeer(t, f, keys.Task.Token)
	q := invoke[p.ApprovalPairResult](t, task, "approval/pair", p.ApprovalPairParams{Workspace: ws})
	decisionPeer(t, f, p.PairingResponse(q.Challenge, ws, keys.Management.Token))
	return task
}

func reopenReply(t *testing.T, peer viewPeer, method string, params any) p.Message {
	t.Helper()
	peer.send(t, "reopen", method, params)
	for {
		m := peer.recv(t)
		if m.Kind() == p.KindNotification {
			continue
		}
		if m.ID != "reopen" {
			t.Fatalf("unexpected response ID %q", m.ID)
		}
		return m
	}
}

func reopenTurn(t *testing.T, e *core.Engine, peer viewPeer, thread p.ThreadID, key string) core.Run {
	t.Helper()
	var r p.TurnResult
	m := reopenReply(t, peer, "turn/start", p.TurnStartParams{Thread: thread, RequestKey: key, Text: "and again"})
	if m.Error != nil {
		t.Fatalf("turn %s: code %d %+v", key, m.Error.Code, m.Error.Data)
	}
	if err := json.Unmarshal(m.Result, &r); err != nil {
		t.Fatal(err)
	}
	return waitTurn(t, e, r.Turn.ID)
}

func TestReopenedScreenContinuesAttendedConversation(t *testing.T) {
	f, e, keys, ws := reopenFixture(t)
	first := reopenScreen(t, f, keys, ws)
	th := invoke[p.ThreadResult](t, first, "thread/start", p.ThreadStartParams{RequestKey: "new", Workspace: ws, Attendance: p.Attended}).Thread
	if r := reopenTurn(t, e, first, th.ID, "one"); r.State != core.Completed {
		t.Fatalf("first turn: %s", r.State)
	}
	second := reopenScreen(t, f, keys, ws)
	r := reopenTurn(t, e, second, th.ID, "two")
	if r.State != core.Completed || r.Attendance != p.Attended || r.Request.Unattended || r.Request.ClientID != keys.Task.Client.ID {
		t.Fatalf("second screen: %s %s unattended=%t", r.State, r.Attendance, r.Request.Unattended)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	<-first.done
	third := reopenScreen(t, f, keys, ws)
	if r := reopenTurn(t, e, third, th.ID, "three"); r.State != core.Completed {
		t.Fatalf("after the first screen closed: %s", r.State)
	}
	for range 2 {
		if m := reopenReply(t, third, "session/attach", p.AttachParams{}); m.Error != nil {
			t.Fatal(m.Error)
		}
	}
	if r := reopenTurn(t, e, third, th.ID, "four"); r.State != core.Completed {
		t.Fatalf("after a replaced subscription: %s", r.State)
	}
}

func TestReopenedScreenRefusals(t *testing.T) {
	for _, tc := range []string{"unpaired", "other-folder", "other-registration", "unattended"} {
		t.Run(tc, func(t *testing.T) {
			f, e, keys, ws := reopenFixture(t)
			first := reopenScreen(t, f, keys, ws)
			start := p.ThreadStartParams{RequestKey: "new", Workspace: ws, Attendance: p.Attended}
			if tc == "unattended" {
				hello := decisionHello(keys.Task.Token)
				first = attendancePeer(t, f)
				invoke[p.InitializeResult](t, first, "session/initialize", hello)
				start.Attendance = p.Unattended
			}
			th := invoke[p.ThreadResult](t, first, "thread/start", start).Thread
			if r := reopenTurn(t, e, first, th.ID, "one"); r.State != core.Completed {
				t.Fatalf("first turn: %s", r.State)
			}
			var other viewPeer
			switch tc {
			case "unpaired":
				other = decisionPeer(t, f, keys.Task.Token)
			case "other-folder":
				elsewhere, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				other = reopenScreen(t, f, keys, elsewhere)
			case "other-registration":
				other = reopenScreen(t, f, setupDecisionKeys(t, f, "another"), ws)
			case "unattended":
				other = reopenScreen(t, f, keys, ws)
			}
			read := reopenReply(t, other, "thread/read", p.ThreadReadParams{Thread: th.ID})
			if read.Error != nil {
				t.Fatalf("read: %+v", read.Error)
			}
			expectFault(t, other, "turn/start", p.TurnStartParams{Thread: th.ID, RequestKey: "two", Text: "and again"}, p.CodeBiv, p.ErrRefused)
			if runs := e.List(); len(runs) != 1 {
				t.Fatalf("a refused screen started a turn: %d runs", len(runs))
			}
		})
	}
}
