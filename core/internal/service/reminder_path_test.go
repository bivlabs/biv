package service

import (
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/reminders"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestReminderPathIsTheEnginesOwn(t *testing.T) {
	engine := t.TempDir() + ":/usr/bin:/bin:/usr/sbin:/sbin"
	t.Setenv("PATH", engine)
	f := newRemindLife(t)
	terminal := "/terminal/bin:/usr/bin"
	screen := WithAttendanceConnection(f.ctx, f.who)
	thread, err := f.s.Start(screen, f.who, p.ThreadStartParams{RequestKey: "typed-reserve", Workspace: f.ws, Attendance: p.Unattended})
	storagecheck.OK(t, err)
	f.thread = thread.Thread.ID
	turn, err := f.s.StartTurn(screen, f.who, p.TurnStartParams{Thread: f.thread, RequestKey: "typed", Text: "hello again",
		Attendance: p.Unattended, Options: &p.TurnOptions{ExecutionPath: &terminal}})
	storagecheck.OK(t, err)
	typed := remindSettled(t, f.ctx, f.e, core.RunID(turn.Turn.ID))
	if typed.ExecutionPath == nil || *typed.ExecutionPath != terminal {
		t.Fatalf("the typed turn kept %v, want %q", typed.ExecutionPath, terminal)
	}
	now := f.now()
	f.add(t, now, now.Add(-time.Minute), reminders.Daily)
	due, err := f.store.Due(now)
	storagecheck.OK(t, err)
	started, err := reminderStart(f.ctx, f.s, f.authority, due[0], now)
	storagecheck.OK(t, err)
	if started.run == "" {
		t.Fatalf("no run started: %+v", started)
	}
	run := remindSettled(t, f.ctx, f.e, started.run)
	if run.Request.Reminder == nil || run.Request.ExecutionPath != nil || run.ExecutionPath == nil || *run.ExecutionPath != engine {
		t.Fatalf("reminder path %v (request %v), want the engine's %q", run.ExecutionPath, run.Request.ExecutionPath, engine)
	}
}
