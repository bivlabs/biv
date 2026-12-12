package service_test

import (
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/removal"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func (f *leaveLife) leaveDrain() {
	for {
		select {
		case <-f.timers:
		default:
			return
		}
	}
}

func (f *leaveLife) leaveLastArmed(t *testing.T) leaveTimer {
	t.Helper()
	var last leaveTimer
	for {
		select {
		case last = <-f.timers:
		default:
			if last.fire == nil {
				t.Fatal("no timer armed")
			}
			return last
		}
	}
}

func TestLeaveForkTakesTheMarkAndTheParentIsRetried(t *testing.T) {
	f := newLeaveLife(t)
	ctx, _ := f.connect(t)
	thread, last := f.screenThread(t, ctx)
	fork, err := f.s.Fork(ctx, f.task, p.ThreadForkParams{Thread: thread, AfterTurn: p.TurnID(last.ID), Attendance: p.Attended, RequestKey: "leave-fork"})
	if err != nil || !fork.Thread.RemoveOnLeave || !f.marked(fork.Thread.ID) {
		t.Fatalf("fork %+v %v, marked %v", fork.Thread, err, f.marked(fork.Thread.ID))
	}
	f.say(t, ctx, fork.Thread.ID, "hello in the fork")
	f.leaveDrain()
	out, err := f.r.Leave(ctx, f.task, p.ThreadLeaveParams{Thread: thread})
	if err != nil || out.Removed || !f.listed(t, thread) || !f.marked(thread) {
		t.Fatalf("leave the original %+v %v", out, err)
	}
	if retry := f.leaveLastArmed(t); retry.d != service.LeaveGrace {
		t.Fatalf("retry armed after %v", retry.d)
	}
	if out, err := f.r.Leave(ctx, f.task, p.ThreadLeaveParams{Thread: fork.Thread.ID}); err != nil || !out.Removed {
		t.Fatalf("leave the fork %+v %v", out, err)
	}
	f.advance(removal.Keep)
	f.leaveLastArmed(t).fire()
	if f.listed(t, thread) || f.marked(thread) || len(f.removed(t, thread)) != 1 {
		t.Fatalf("original after its fork went: listed %v, marked %v, removals %+v", f.listed(t, thread), f.marked(thread), f.removed(t, thread))
	}
}

func TestLeaveHeldByEveryScreenThatReadIt(t *testing.T) {
	f := newLeaveLife(t)
	a, _ := f.connect(t)
	th, err := f.s.Start(a, f.task, p.ThreadStartParams{Workspace: f.ws, Attendance: p.Attended, RequestKey: "leave-read"})
	if err != nil {
		t.Fatal(err)
	}
	thread := th.Thread.ID
	f.say(t, a, thread, "hello")
	b, loseB := f.connect(t)
	cut, err := f.s.Cut(b, f.task, thread)
	if err != nil {
		t.Fatal(err)
	}
	if read, err := f.s.Read(b, f.task, p.ThreadReadParams{Thread: thread}, cut); err != nil || read.Thread.RemoveOnLeave {
		t.Fatalf("read before the mark %+v %v", read.Thread, err)
	}
	f.say(t, a, thread, leaveMarkWords)
	f.leaveDrain()
	out, err := f.r.Leave(a, f.task, p.ThreadLeaveParams{Thread: thread})
	if err != nil || out.Removed || !f.listed(t, thread) || !f.marked(thread) {
		t.Fatalf("leave while another screen has it open %+v %v", out, err)
	}
	loseB()
	timer := f.armed(t)
	if timer.d != service.LeaveGrace {
		t.Fatalf("armed after %v", timer.d)
	}
	f.advance(service.LeaveGrace)
	timer.fire()
	if f.listed(t, thread) || f.marked(thread) {
		t.Fatalf("after the last screen went: listed %v, marked %v", f.listed(t, thread), f.marked(thread))
	}
}

func TestLeaveFailedRemovalIsRetried(t *testing.T) {
	f := newLeaveLife(t)
	ctx, _ := f.connect(t)
	thread, _ := f.screenThread(t, ctx)
	closed, err := removal.Open(f.removalDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	working := f.r.Registry
	f.r.Registry = closed
	f.leaveDrain()
	out, err := f.r.Leave(ctx, f.task, p.ThreadLeaveParams{Thread: thread})
	f.r.Registry = working
	if err == nil || out.Removed || !f.listed(t, thread) || !f.marked(thread) {
		t.Fatalf("failed leave %+v %v, listed %v, marked %v", out, err, f.listed(t, thread), f.marked(thread))
	}
	timer := f.leaveLastArmed(t)
	if timer.d != service.LeaveGrace {
		t.Fatalf("retry armed after %v", timer.d)
	}
	f.advance(service.LeaveGrace)
	timer.fire()
	if f.listed(t, thread) || f.marked(thread) || len(f.removed(t, thread)) != 1 {
		t.Fatalf("after the retry: listed %v, marked %v", f.listed(t, thread), f.marked(thread))
	}
}

func TestLeaveRestoreBringsBackTheMemoryMode(t *testing.T) {
	f := newLeaveLife(t)
	ctx, _ := f.connect(t)
	thread, _ := f.screenThread(t, ctx)
	if out, err := f.r.Leave(ctx, f.task, p.ThreadLeaveParams{Thread: thread}); err != nil || !out.Removed {
		t.Fatalf("leave %+v %v", out, err)
	}
	records := f.removed(t, thread)
	caller := f.say(t, f.tctx, f.newThread(t), "hello")
	back, err := f.r.RemoveConversation(f.tctx, caller, "call", runtools.RemoveConversationArgs{Action: runtools.RemoveRestore, Words: records[0].Title})
	if err != nil || !back.Done {
		t.Fatalf("restore %+v %v", back, err)
	}
	if mode := f.mode(t, thread); mode != memory.MemoryOn {
		t.Fatalf("memory after the restore: %s", mode)
	}
}

func TestLeaveWaitsBeforeTryingTheRemoval(t *testing.T) {
	f := newLeaveLife(t)
	ctx, _ := f.connect(t)
	thread, _ := f.screenThread(t, ctx)
	result, err := f.s.StartTurn(ctx, f.task, p.TurnStartParams{RequestKey: "leave-wait", Thread: thread, Text: leaveSlowWords, InputSource: p.InputTyped})
	if err != nil {
		t.Fatal(err)
	}
	<-f.model.slow
	tried, waiting := 0, false
	service.LeaveOnTry(f.r, func(th p.ThreadID) {
		if th == thread {
			tried++
			waiting = service.LeaveWaiting(f.r, thread)
		}
	})
	out, err := f.r.Leave(ctx, f.task, p.ThreadLeaveParams{Thread: thread})
	if err != nil || out.Removed || tried != 1 || !waiting {
		t.Fatalf("leave during a turn %+v %v: tried %d, waiting while tried %v", out, err, tried, waiting)
	}
	close(f.model.release)
	f.awaitTurn(t, core.RunID(result.Turn.ID), leaveSlowWords)
}

func TestLeaveMarkIsSavedBeforeMemorySwitches(t *testing.T) {
	f := newLeaveLife(t)
	ctx, _ := f.connect(t)
	th, err := f.s.Start(ctx, f.task, p.ThreadStartParams{Workspace: f.ws, Attendance: p.Attended, RequestKey: "leave-save"})
	if err != nil {
		t.Fatal(err)
	}
	run := f.say(t, ctx, th.Thread.ID, "hello")
	closed, err := removal.OpenMarks(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	working := f.r.Marks
	f.r.Marks = closed
	out, err := f.r.RemoveConversation(f.tctx, run, "call", runtools.RemoveConversationArgs{Action: runtools.RemoveOnLeave})
	f.r.Marks = working
	if err == nil || out.Done {
		t.Fatalf("mark %+v %v", out, err)
	}
	if mode := f.mode(t, th.Thread.ID); mode != memory.MemoryOn || f.marked(th.Thread.ID) {
		t.Fatalf("memory %s, marked %v", mode, f.marked(th.Thread.ID))
	}
}
