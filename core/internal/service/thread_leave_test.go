package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/removal"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

const (
	leaveMarkWords = "don't keep this conversation"
	leaveKeepWords = "no, keep it"
	leaveSlowWords = "work slowly"
)

type leaveModel struct {
	turnFixture
	slow    chan struct{}
	release chan struct{}
}

func (m leaveModel) Complete(ctx context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	last := in.Messages[len(in.Messages)-1]
	call := func(action string) (provider.Turn, error) {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "leave-" + action, Name: "remove_conversation",
			Arguments: []byte(`{"action":"` + action + `"}`)}}}, nil
	}
	switch {
	case last.Role == provider.User && last.Content == leaveMarkWords:
		return call(runtools.RemoveOnLeave)
	case last.Role == provider.User && last.Content == leaveKeepWords:
		return call(runtools.KeepOnLeave)
	case last.Role == provider.User && last.Content == leaveSlowWords:
		m.slow <- struct{}{}
		select {
		case <-m.release:
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
	}
	return provider.Turn{Text: "Done."}, nil
}

type leaveTimer struct {
	d    time.Duration
	fire func()
}

type leaveLife struct {
	*memoryLife
	model  leaveModel
	r      *service.ThreadRemoval
	mu     sync.Mutex
	clock  time.Time
	timers chan leaveTimer
	stop   func()
}

func newLeaveLife(t *testing.T) *leaveLife {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r := &service.ThreadRemoval{}
	model := leaveModel{slow: make(chan struct{}, 1), release: make(chan struct{})}
	f := &leaveLife{model: model, clock: time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC), timers: make(chan leaveTimer, 64)}
	f.memoryLife = leaveMemoryLife(t, true, model, func(c *core.Config) { c.Conversations = r })
	f.r = f.start(t, r, f.s)
	return f
}

func (f *leaveLife) start(t *testing.T, r *service.ThreadRemoval, threads *service.Threads) *service.ThreadRemoval {
	t.Helper()
	reg, err := removal.Open(f.removalDir)
	if err != nil {
		t.Fatal(err)
	}
	marks, err := removal.OpenMarks(f.removalDir, func(err error) { t.Error(err) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := errors.Join(reg.Close(), marks.Close()); err != nil {
			t.Error(err)
		}
	})
	r.Threads, r.Registry, r.Marks, r.Now = threads, reg, marks, f.now
	threads.Leaving = r
	service.LeaveSetTimer(r, func(d time.Duration, fire func()) func() bool {
		f.timers <- leaveTimer{d, fire}
		return func() bool { return true }
	})
	f.stop = r.Start(f.tctx)
	t.Cleanup(f.stop)
	return r
}

func (f *leaveLife) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clock
}

func (f *leaveLife) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock = f.clock.Add(d)
}

func (f *leaveLife) armed(t *testing.T) leaveTimer {
	t.Helper()
	select {
	case timer := <-f.timers:
		return timer
	case <-f.tctx.Done():
		t.Fatal("no timer armed")
		return leaveTimer{}
	}
}

func (f *leaveLife) connect(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	life, cancel := context.WithCancel(f.tctx)
	ctx := service.WithAttendanceConnection(life, f.task)
	service.EnablePairing(ctx, nil)
	if err := f.leavePair(ctx); err != nil {
		t.Fatal(err)
	}
	return ctx, cancel
}

func (f *leaveLife) screenThread(t *testing.T, ctx context.Context) (p.ThreadID, core.Run) {
	t.Helper()
	f.n++
	th, err := f.s.Start(ctx, f.task, p.ThreadStartParams{Workspace: f.ws, Attendance: p.Attended, RequestKey: "leave-" + string(rune('a'+f.n))})
	if err != nil {
		t.Fatal(err)
	}
	return th.Thread.ID, f.say(t, ctx, th.Thread.ID, leaveMarkWords)
}

func (f *leaveLife) listed(t *testing.T, thread p.ThreadID) bool {
	t.Helper()
	list, err := f.s.List(f.tctx, f.task, p.ThreadListParams{Workspace: f.ws, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(list.Threads, func(th p.Thread) bool { return th.ID == thread })
}

func (f *leaveLife) say(t *testing.T, ctx context.Context, thread p.ThreadID, text string) core.Run {
	t.Helper()
	f.n++
	result, err := f.s.StartTurn(ctx, f.task, p.TurnStartParams{RequestKey: "say-" + string(rune('a'+f.n)), Thread: thread, Text: text, InputSource: p.InputTyped})
	if err != nil {
		t.Fatal(err)
	}
	r, _ := f.awaitTurn(t, core.RunID(result.Turn.ID), text)
	return r
}

func (f *leaveLife) marked(thread p.ThreadID) bool {
	_, ok := f.r.Marks.Marked(string(thread))
	return ok
}

func (f *leaveLife) mode(t *testing.T, thread p.ThreadID) memory.ControlMode {
	t.Helper()
	state, err := f.s.Engine.MemoryControl(f.tctx, memory.ControlKey{Workspace: f.ws, SessionID: string(thread)})
	if err != nil {
		t.Fatal(err)
	}
	return state.Mode
}

func (f *leaveLife) toolResult(t *testing.T, run core.Run) runtools.RemoveConversationResult {
	t.Helper()
	_, events, _, err := f.s.Engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if m := ev.Message; m != nil && m.Role == provider.ToolRole {
			var out runtools.RemoveConversationResult
			if err := json.Unmarshal([]byte(m.Content), &out); err != nil {
				t.Fatalf("tool result %q: %v", m.Content, err)
			}
			return out
		}
	}
	t.Fatal("no remove_conversation result")
	return runtools.RemoveConversationResult{}
}

func (f *leaveLife) removed(t *testing.T, thread p.ThreadID) []removal.Record {
	t.Helper()
	var out []removal.Record
	for _, record := range f.r.Registry.Records() {
		if record.Thread == string(thread) {
			out = append(out, record)
		}
	}
	return out
}

func TestLeaveMarksFromARunningTurnAndUnmarks(t *testing.T) {
	f := newLeaveLife(t)
	ctx, _ := f.connect(t)
	thread, mark := f.screenThread(t, ctx)
	if out := f.toolResult(t, mark); !out.Done || out.Action != runtools.RemoveOnLeave || out.Said == "" || out.Refused != "" {
		t.Fatalf("mark result %+v", out)
	}
	if !f.marked(thread) || f.mode(t, thread) != memory.RecallOnly {
		t.Fatalf("marked %v, memory %s", f.marked(thread), f.mode(t, thread))
	}
	keep := f.say(t, ctx, thread, leaveKeepWords)
	if out := f.toolResult(t, keep); !out.Done || out.Action != runtools.KeepOnLeave || out.Said == "" {
		t.Fatalf("unmark result %+v", out)
	}
	if f.marked(thread) || f.mode(t, thread) != memory.MemoryOn {
		t.Fatalf("after unmark: marked %v, memory %s", f.marked(thread), f.mode(t, thread))
	}
	if _, err := f.r.Leave(ctx, f.task, p.ThreadLeaveParams{Thread: thread}); err != nil || !f.listed(t, thread) {
		t.Fatalf("an unmarked conversation left: %v, listed %v", err, f.listed(t, thread))
	}
}

func TestLeaveUnmarkKeepsAModeThePersonChanged(t *testing.T) {
	f := newLeaveLife(t)
	ctx, _ := f.connect(t)
	thread, _ := f.screenThread(t, ctx)
	key := memory.ControlKey{Workspace: f.ws, SessionID: string(thread)}
	state, err := f.s.Engine.MemoryControl(f.tctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Engine.ChangeMemoryControl(f.tctx, memory.ControlChange{ControlKey: key, RequestID: "person-off",
		ExpectedRevision: state.Revision, Mode: memory.MemoryOff}, core.MemoryControlAccess{User: true, Workspace: true}); err != nil {
		t.Fatal(err)
	}
	f.say(t, ctx, thread, leaveKeepWords)
	if f.marked(thread) || f.mode(t, thread) != memory.MemoryOff {
		t.Fatalf("marked %v, memory %s", f.marked(thread), f.mode(t, thread))
	}
}

func TestLeaveRefusesAConversationNoScreenHolds(t *testing.T) {
	f := newLeaveLife(t)
	out, err := f.r.RemoveConversation(f.tctx, core.Run{SessionID: "legacy-session"}, "call", runtools.RemoveConversationArgs{Action: runtools.RemoveOnLeave})
	if err != nil || out.Done || out.Refused != runtools.RemoveNotAttended || f.marked("legacy-session") {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestLeaveRemovesOnTheExplicitLeaveAndBringsBack(t *testing.T) {
	f := newLeaveLife(t)
	ctx, _ := f.connect(t)
	thread, _ := f.screenThread(t, ctx)
	out, err := f.r.Leave(ctx, f.task, p.ThreadLeaveParams{Thread: thread})
	if err != nil || !out.Removed || f.listed(t, thread) || f.marked(thread) {
		t.Fatalf("leave %+v %v, listed %v, marked %v", out, err, f.listed(t, thread), f.marked(thread))
	}
	records := f.removed(t, thread)
	if len(records) != 1 || records[0].State != removal.Removed || !records[0].Until.Equal(f.now().Add(removal.Keep)) {
		t.Fatalf("records %+v", records)
	}
	caller := f.say(t, f.tctx, f.newThread(t), "hello")
	f.advance(removal.Keep - time.Minute)
	back, err := f.r.RemoveConversation(f.tctx, caller, "call", runtools.RemoveConversationArgs{Action: runtools.RemoveRestore, Words: records[0].Title})
	if err != nil || !back.Done || !f.listed(t, thread) {
		t.Fatalf("restore %+v %v", back, err)
	}
}

func TestLeaveWhileATurnRunsWaitsForTheTurn(t *testing.T) {
	f := newLeaveLife(t)
	ctx, _ := f.connect(t)
	thread, _ := f.screenThread(t, ctx)
	result, err := f.s.StartTurn(ctx, f.task, p.TurnStartParams{RequestKey: "slow", Thread: thread, Text: leaveSlowWords, InputSource: p.InputTyped})
	if err != nil {
		t.Fatal(err)
	}
	<-f.model.slow
	out, err := f.r.Leave(ctx, f.task, p.ThreadLeaveParams{Thread: thread})
	if err != nil || out.Removed || !f.marked(thread) {
		t.Fatalf("leave during a turn %+v %v", out, err)
	}
	close(f.model.release)
	f.awaitTurn(t, core.RunID(result.Turn.ID), leaveSlowWords)
	f.r.Settled(thread)
	timer := f.armed(t)
	if timer.d != 0 {
		t.Fatalf("retry armed after %v", timer.d)
	}
	timer.fire()
	if f.listed(t, thread) || f.marked(thread) || len(f.removed(t, thread)) != 1 {
		t.Fatalf("after the turn: listed %v, marked %v", f.listed(t, thread), f.marked(thread))
	}
}

func TestLeaveLostLinkIsNotLeaving(t *testing.T) {
	for _, back := range []bool{true, false} {
		f := newLeaveLife(t)
		ctx, lose := f.connect(t)
		thread, _ := f.screenThread(t, ctx)
		lose()
		timer := f.armed(t)
		if timer.d != service.LeaveGrace || !f.marked(thread) {
			t.Fatalf("back %v: armed after %v, marked %v", back, timer.d, f.marked(thread))
		}
		if back {
			again, _ := f.connect(t)
			cut, err := f.s.Cut(again, f.task, thread)
			if err != nil {
				t.Fatal(err)
			}
			read, err := f.s.Read(again, f.task, p.ThreadReadParams{Thread: thread}, cut)
			if err != nil || !read.Thread.RemoveOnLeave {
				t.Fatalf("reread %+v %v", read.Thread, err)
			}
		}
		f.advance(service.LeaveGrace)
		timer.fire()
		if f.listed(t, thread) != back || f.marked(thread) != back {
			t.Fatalf("back %v: listed %v, marked %v", back, f.listed(t, thread), f.marked(thread))
		}
	}
}

func TestLeaveRestartIsNotLeaving(t *testing.T) {
	for _, back := range []bool{true, false} {
		f := newLeaveLife(t)
		ctx, lose := f.connect(t)
		thread, _ := f.screenThread(t, ctx)
		f.stop()
		lose()
		threads := service.NewThreads(f.s.Engine, present.English)
		r := f.start(t, &service.ThreadRemoval{}, threads)
		timer := f.armed(t)
		if timer.d != service.LeaveGrace || !f.marked(thread) {
			t.Fatalf("back %v: armed after %v, marked %v", back, timer.d, f.marked(thread))
		}
		if back {
			again, _ := f.connect(t)
			cut, err := threads.Cut(again, f.task, thread)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := threads.Read(again, f.task, p.ThreadReadParams{Thread: thread}, cut); err != nil {
				t.Fatal(err)
			}
		}
		f.advance(service.LeaveGrace)
		timer.fire()
		_, marked := r.Marks.Marked(string(thread))
		if f.listed(t, thread) != back || marked != back {
			t.Fatalf("back %v: listed %v, marked %v", back, f.listed(t, thread), marked)
		}
	}
}

func TestLeaveRestartFinishesARemovalCutShort(t *testing.T) {
	f := newLeaveLife(t)
	ctx, lose := f.connect(t)
	thread, _ := f.screenThread(t, ctx)
	f.say(t, ctx, thread, "a second turn")
	lose()
	f.armed(t)
	caller := f.say(t, f.tctx, f.thread, "hello")
	if out, err := f.r.RemoveConversation(f.tctx, caller, "call", runtools.RemoveConversationArgs{Action: runtools.RemoveRemove, Words: leaveMarkWords}); err != nil || !out.Done {
		t.Fatalf("remove %+v %v", out, err)
	}
	f.armed(t)
	f.stop()
	r := f.start(t, &service.ThreadRemoval{}, service.NewThreads(f.s.Engine, present.English))
	timer := f.armed(t)
	f.advance(service.LeaveGrace)
	timer.fire()
	if _, marked := r.Marks.Marked(string(thread)); marked || len(f.removed(t, thread)) != 1 {
		t.Fatalf("marked %v, removals %+v", marked, f.removed(t, thread))
	}
}

func TestLeaveScriptConversationGoesWhenItsRunEnds(t *testing.T) {
	f := newLeaveLife(t)
	ctx, _ := f.connect(t)
	th, err := f.s.Start(ctx, f.task, p.ThreadStartParams{Workspace: f.ws, Attendance: p.Unattended, RequestKey: "script", RemoveOnLeave: true})
	if err != nil || !th.Thread.RemoveOnLeave || !f.marked(th.Thread.ID) {
		t.Fatalf("start %+v %v", th, err)
	}
	result, err := f.s.StartTurn(ctx, f.task, p.TurnStartParams{RequestKey: "script-turn", Thread: th.Thread.ID, Text: "hello", Attendance: p.Unattended})
	if err != nil {
		t.Fatal(err)
	}
	f.awaitTurn(t, core.RunID(result.Turn.ID), "hello")
	out, err := f.r.Leave(ctx, f.task, p.ThreadLeaveParams{Thread: th.Thread.ID})
	if err != nil || !out.Removed || f.listed(t, th.Thread.ID) {
		t.Fatalf("leave %+v %v", out, err)
	}
	if _, err := f.s.Start(ctx, f.task, p.ThreadStartParams{Workspace: f.ws, RequestKey: "legacy", RemoveOnLeave: true}); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("a start no connection holds: %v", err)
	}
}
