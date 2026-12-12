package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/store/reservations"
	p "github.com/bivlabs/biv/core/protocol"
)

type continuityScreen struct {
	context.Context
	who control.Principal
}

type continuityFixture struct {
	*memoryLife
	store *control.Store
	op    control.Principal
	old   control.SetupResult
}

func newContinuityFixture(t *testing.T, life *memoryLife) *continuityFixture {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	store, op := legacyPrincipal(t)
	expires := time.Now().UTC().Add(control.SetupRenewal - time.Hour).Truncate(time.Second)
	issue := func(key string, grants []string) control.Issued {
		t.Helper()
		got, err := store.Register(op, control.Registration{RequestID: key, ClientName: "screen", Workspaces: []string{"/"}, Grants: grants, ExpiresAt: expires})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	return &continuityFixture{life, store, op, control.SetupResult{Task: issue("setup_first_task", life.task.Descriptor().Grants), Management: issue("setup_first_management", life.manager.Descriptor().Grants)}}
}

func (f *continuityFixture) renew(t *testing.T) control.SetupResult {
	t.Helper()
	pair, err := f.store.SetupClient(f.op, "screen")
	if err != nil || pair.Status != control.SetupRenewed || pair.Task.Client.ID == f.old.Task.Client.ID {
		t.Fatalf("renewal status=%s error=%v", pair.Status, err)
	}
	return pair
}

func (f *continuityFixture) open(t *testing.T, pair control.SetupResult, paired bool) continuityScreen {
	t.Helper()
	who, err := f.store.Authenticate(pair.Task.Token)
	if err != nil {
		t.Fatal(err)
	}
	c := service.WithAttendanceConnection(f.tctx, who)
	service.EnablePairing(c, nil)
	if paired {
		q, err := f.s.PairApprovals(c, who, p.ApprovalPairParams{Workspace: f.ws})
		if err != nil {
			t.Fatal(err)
		}
		mgr, b, err := f.store.AuthenticateDecision(c, p.PairingResponse(q.Challenge, f.ws, pair.Management.Token))
		if err != nil {
			t.Fatal(err)
		}
		service.EnablePairing(service.WithAttendanceConnection(c, mgr), b)
	}
	return continuityScreen{c, who}
}

func (f *continuityFixture) reserve(t *testing.T, c continuityScreen, mode p.Attendance, key string) p.ThreadID {
	t.Helper()
	res, err := f.s.Start(c, c.who, p.ThreadStartParams{RequestKey: key, Workspace: f.ws, Attendance: mode})
	if err != nil {
		t.Fatal(err)
	}
	return res.Thread.ID
}

func (f *continuityFixture) read(t *testing.T, c continuityScreen, thread p.ThreadID) {
	t.Helper()
	cut, err := f.s.Cut(c, c.who, thread)
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.s.Read(c, c.who, p.ThreadReadParams{Thread: thread}, cut)
	if err != nil || got.Thread.ID != thread {
		t.Fatalf("read thread=%s error=%v", got.Thread.ID, err)
	}
}

func (f *continuityFixture) send(c continuityScreen, thread p.ThreadID, text string) (p.TurnResult, error) {
	return f.s.StartTurn(c, c.who, p.TurnStartParams{Thread: thread, RequestKey: text, Text: text, InputSource: p.InputTyped})
}

func TestAttendanceReservationContinuity(t *testing.T) {
	for _, mode := range []string{"restart", "renewal", "restart-and-renewal"} {
		t.Run(mode, func(t *testing.T) {
			f := newContinuityFixture(t, newMemoryLife(t, true))
			dir := t.TempDir()
			s, _, err := reservations.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			f.s.Durable = s
			thread := f.reserve(t, f.open(t, f.old, true), p.Attended, "empty")
			if mode == "renewal" {
				defer s.Close()
			} else {
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				s, records, err := reservations.Open(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				f.s = service.NewThreads(f.s.Engine, present.English)
				f.s.Durable = s
				if err := f.s.Recover(f.tctx, records); err != nil {
					t.Fatal(err)
				}
			}
			pair := f.old
			if mode != "restart" {
				pair = f.renew(t)
			}
			c := f.open(t, pair, true)
			f.read(t, c, thread)
			res, err := f.send(c, thread, "hello")
			if err != nil {
				t.Fatal(err)
			}
			r, _ := f.awaitTurn(t, core.RunID(res.Turn.ID), "hello")
			if r.Request.ClientID != pair.Task.Client.ID || r.Request.OwnerInput == nil {
				t.Fatal("wrong submitter or unmarked input")
			}
		})
	}
}

func TestAttendanceContinuityBoundaries(t *testing.T) {
	f := newContinuityFixture(t, newMemoryLife(t, true))
	old := f.open(t, f.old, true)
	thread := f.reserve(t, old, p.Attended, "original")
	pair := f.renew(t)
	current := f.open(t, pair, true)
	refused := func(label string, c continuityScreen, id p.ThreadID) {
		t.Helper()
		f.read(t, c, id)
		if _, err := f.send(c, id, label); !errors.Is(err, service.ErrAttendanceUnavailable) {
			t.Fatalf("%s: %v", label, err)
		}
	}
	other, err := f.store.SetupClient(f.op, "other-screen")
	if err != nil {
		t.Fatal(err)
	}
	refused("different name", f.open(t, other, true), thread)
	refused("unpaired", f.open(t, pair, false), thread)
	limited, err := f.store.Register(f.op, control.Registration{RequestID: "limited", ClientName: "screen", Workspaces: []string{"/"}, Grants: []string{"read", "submit"}, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	limitedScreen := f.open(t, control.SetupResult{Task: limited}, false)
	refused("other grants", current, f.reserve(t, limitedScreen, p.Attended, "limited"))
	legacy := p.ThreadID(string(p.Attended) + p.AttendanceSeparator + "legacy")
	if err := f.s.Recover(f.tctx, []reservations.Record{{Thread: string(legacy), Workspace: f.ws, CreatedAt: time.Now().UTC(), Key: "legacy", Digest: "digest"}}); err != nil {
		t.Fatal(err)
	}
	refused("unknown registration", current, legacy)
	empty := f.reserve(t, old, p.Attended, "still-empty")
	first, err := f.send(old, thread, "earlier turn")
	if err != nil {
		t.Fatal(err)
	}
	f.awaitTurn(t, core.RunID(first.Turn.ID), "earlier turn")
	ok, err := f.send(current, thread, "before revocation")
	if err != nil {
		t.Fatal(err)
	}
	f.awaitTurn(t, core.RunID(ok.Turn.ID), "before revocation")
	if err := f.store.Revoke(f.op, f.old.Task.Client.ID); err != nil {
		t.Fatal(err)
	}
	fresh := f.open(t, pair, true)
	refused("revoked earlier turn", fresh, thread)
	refused("revoked reservation", fresh, empty)
}

func TestAttendanceRunningContinuity(t *testing.T) {
	for _, mode := range []p.Attendance{p.Attended, p.Unattended} {
		t.Run(string(mode), func(t *testing.T) {
			model := &depthModel{started: make(chan struct{}, 1), release: make(chan struct{})}
			f := newContinuityFixture(t, memoryLifeWithBackend(t, true, model))
			defer close(model.release)
			old := f.open(t, f.old, true)
			thread := f.reserve(t, old, mode, "running")
			started, err := f.send(old, thread, "fixture:pause")
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-model.started:
			case <-f.tctx.Done():
				t.Fatal(f.tctx.Err())
			}
			turn := started.Turn.ID
			c := f.open(t, f.renew(t), true)
			if mode == p.Unattended {
				if _, err := f.s.Stop(c, c.who, p.TurnStopParams{Turn: turn, RequestKey: "stop"}); err != nil {
					t.Fatalf("stop: %v", err)
				}
				r, _, err := f.s.Engine.Status(core.RunID(turn))
				if err != nil || r.State != core.Cancelled {
					t.Fatalf("stopped state=%s error=%v", r.State, err)
				}
				if _, err := f.s.Resume(c, c.who, p.TurnResumeParams{Turn: turn, Mode: p.ResumeContinue, RequestKey: "continue"}); !errors.Is(err, control.ErrForbidden) {
					t.Fatalf("continue: %v", err)
				}
				return
			}
			f.read(t, c, thread)
			if _, err := f.s.Steer(c, c.who, p.TurnSteerParams{RequestKey: "steer", Turn: turn, Text: "short answers", InputSource: p.InputTyped}); err != nil {
				t.Fatal(err)
			}
			_, events, _, err := f.s.Engine.Snapshot(core.RunID(turn), 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, ev := range events {
				if ev.Kind == "instruction_queued" && ev.Instruction != nil && ev.Instruction.Text == "short answers" {
					if ev.Owner != nil || ev.Instruction.OwnerInput != nil {
						t.Fatal("renewed registration marked an earlier turn's steer")
					}
					return
				}
			}
			t.Fatal("missing queued instruction")
		})
	}
}

func TestAttendanceHistoryContinuity(t *testing.T) {
	f := newContinuityFixture(t, newMemoryLife(t, true))
	old := f.open(t, f.old, true)
	thread := f.reserve(t, old, p.Attended, "history")
	first, err := f.send(old, thread, "Remember short paragraphs")
	if err != nil {
		t.Fatal(err)
	}
	r, seq := f.awaitTurn(t, core.RunID(first.Turn.ID), "Remember short paragraphs")
	c := f.open(t, f.renew(t), true)
	f.read(t, c, thread)
	if _, err := f.m.List(c, c.who, ref(r)); !errors.Is(err, control.ErrForbidden) {
		t.Fatalf("old-turn list: %v", err)
	}
	if _, err := f.m.Save(c, c.who, change(r, seq, "preference-short", "short paragraphs", 0)); !errors.Is(err, control.ErrForbidden) {
		t.Fatalf("old-turn save: %v", err)
	}
	next, err := f.send(c, thread, "Remember numbered lists")
	if err != nil {
		t.Fatal(err)
	}
	r, seq = f.awaitTurn(t, core.RunID(next.Turn.ID), "Remember numbered lists")
	note, err := f.m.Save(c, c.who, change(r, seq, "preference-lists", "numbered lists", 0))
	if err != nil || note.Revision == 0 {
		t.Fatalf("new-turn save: revision=%d error=%v", note.Revision, err)
	}
	got, err := f.m.List(c, c.who, ref(r))
	if err != nil || len(got.Notes) != 1 || got.Notes[0].ID != note.ID {
		t.Fatalf("new-turn list: %+v %v", got, err)
	}
}
