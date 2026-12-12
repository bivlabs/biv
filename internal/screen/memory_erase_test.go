package screen

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/view"
)

type eraseRecorder struct {
	available  bool
	preview    p.MemoryErasePreview
	previewErr error
	outcome    p.MemoryEraseOutcome
	confirmErr error
	refs       []p.MemoryControlRef
	confirms   []string
}

func (r *eraseRecorder) MemoryEraseAvailable() bool { return r.available }
func (r *eraseRecorder) PreviewErase(_ context.Context, ref p.MemoryControlRef) (p.MemoryErasePreview, []p.MemoryControlNote, error) {
	r.refs = append(r.refs, ref)
	return r.preview, []p.MemoryControlNote{{MemoryControlKey: r.preview.Keys[0], Revision: 1, Content: "fixture note"}}, r.previewErr
}
func (r *eraseRecorder) ConfirmErase(_ context.Context, sha string) (p.MemoryEraseOutcome, error) {
	r.confirms = append(r.confirms, sha)
	return r.outcome, r.confirmErr
}

type markerPeer struct {
	*composerPeer
	result p.TurnResult
}

func (c markerPeer) StartTurn(ctx context.Context, q p.TurnStartParams) (p.TurnResult, error) {
	_, err := c.composerPeer.StartTurn(ctx, q)
	return c.result, err
}

var eraseMarker = p.TurnResult{Turn: p.Turn{ID: "erase-turn", Thread: "thread"}, MemoryErase: "user"}

func eraseScreen(t *testing.T, available bool) (*Model, *eraseRecorder, *time.Time) {
	t.Helper()
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	m := New(Options{Thread: "thread", Language: "en", DraftDir: t.TempDir()}, nil)
	now := time.Now()
	m.now = func() time.Time { return now }
	r := &eraseRecorder{available: available, preview: p.MemoryErasePreview{SHA256: "preview-digest", ExpiresAt: now.Add(90 * time.Second),
		Keys: []p.MemoryControlKey{{Scope: "user", ID: "color"}, {Scope: "user", ID: "tone"}}}}
	slot[eraseSlot](m).peer = r
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return m, r, &now
}

func runErase(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			runErase(m, c)
		}
	case eraseReply:
		m.Update(msg)
	}
}

func openErase(t *testing.T, m *Model) {
	t.Helper()
	_, cmd := m.Update(submitResult{start: &p.TurnStartParams{RequestKey: "erase", Thread: "thread"}, result: eraseMarker, incarnation: m.state.Incarnation})
	runErase(m, cmd)
}

func TestSendStartKeepsTheEraseMarker(t *testing.T) {
	peer := markerPeer{&composerPeer{}, eraseMarker}
	if r := sendStart(t.Context(), peer, p.TurnStartParams{RequestKey: "k", Thread: "thread"}, "boot"); r.result.MemoryErase != "user" || r.result.Turn.ID != "erase-turn" {
		t.Fatalf("%+v", r.result)
	}
}

func TestEraseFlowOpensOnCancelAndKeepsEverything(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r, _ := eraseScreen(t, true)
		_, cmd := m.Update(submitResult{start: &p.TurnStartParams{RequestKey: "erase", Thread: "thread"}, result: eraseMarker, incarnation: m.state.Incarnation})
		if f := slot[eraseSlot](m).flow; f == nil || !f.loading || m.notice != m.frame.Copy.MemoryErase.Preparing || m.card(20) != nil {
			t.Fatal("marker did not start loading the preview")
		}
		m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
		if m.input.text != "" || m.composerFocused() {
			t.Fatal("composer accepted input while the preview loads")
		}
		runErase(m, cmd)
		f := slot[eraseSlot](m).flow
		if f == nil || f.loading || f.state.Phase != parts.MemoryErasePreviewPhase || f.state.Selected != 1 || len(f.state.Notes) != 1 {
			t.Fatalf("flow %+v", f)
		}
		if !slices.Equal(r.refs, []p.MemoryControlRef{{Turn: "erase-turn", Scope: "user"}}) || len(m.card(20)) == 0 {
			t.Fatalf("preview %v", r.refs)
		}
		m.View()
		press(m, tea.KeyEnter, false)
		if slot[eraseSlot](m).flow != nil || len(r.confirms) != 0 || m.notice != m.frame.Copy.MemoryErase.Kept {
			t.Fatalf("cancel: flow %v confirms %v", slot[eraseSlot](m).flow, r.confirms)
		}
		openErase(t, m)
		press(m, tea.KeyEscape, false)
		if slot[eraseSlot](m).flow != nil || len(r.confirms) != 0 {
			t.Fatal("Esc did not close without confirming")
		}
	})
}

func TestEraseFlowConfirmsOnceAfterArming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r, _ := eraseScreen(t, true)
		r.outcome = p.MemoryEraseOutcome{Erased: r.preview.Keys, Remaining: []p.MemoryControlKey{}}
		openErase(t, m)
		s := &slot[eraseSlot](m).flow.state
		press(m, tea.KeyUp, false)
		press(m, tea.KeyEnter, false)
		if s.Phase != parts.MemoryEraseArmedPhase || len(r.confirms) != 0 {
			t.Fatal("erase did not only arm")
		}
		press(m, tea.KeyEscape, false)
		if s.Phase != parts.MemoryErasePreviewPhase || s.Selected != 1 {
			t.Fatal("Esc did not return to cancel")
		}
		press(m, tea.KeyUp, false)
		press(m, tea.KeyEnter, false)
		if _, held := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, IsRepeat: true}); held != nil || len(r.confirms) != 0 {
			t.Fatal("a held Enter confirmed")
		}
		confirm := press(m, tea.KeyEnter, false)
		if confirm == nil || press(m, tea.KeyEnter, false) != nil {
			t.Fatal("expected exactly one confirmation in flight")
		}
		runErase(m, confirm)
		if !slices.Equal(r.confirms, []string{"preview-digest"}) || s.Phase != parts.MemoryEraseOutcomePhase || len(s.Outcome.Erased) != 2 {
			t.Fatalf("confirms %v outcome %+v", r.confirms, s.Outcome)
		}
		press(m, tea.KeyEnter, false)
		if slot[eraseSlot](m).flow != nil {
			t.Fatal("outcome did not close")
		}
	})
}

func TestEraseConfirmErrorsMapToStopCodes(t *testing.T) {
	fault := func(kind p.ErrorKind) error {
		return &p.Error{Code: p.CodeBiv, Message: "fixture", Data: &p.ErrorData{Kind: kind}}
	}
	for _, tc := range []struct {
		name    string
		err     error
		expired bool
		want    string
	}{
		{"conflict", fault(p.ErrConflict), false, "scope_changed"},
		{"refused", fault(p.ErrRefused), false, "unconfirmed"},
		{"forbidden", &p.Error{Code: p.CodeBiv, Message: "fixture"}, false, "unconfirmed"},
		{"pairing", conn.ErrPairingRequired, false, "unconfirmed"},
		{"connection", conn.ErrDisconnected, false, "unconfirmed"},
		{"other", fault(p.ErrLimitReached), false, ""},
		{"internal", &p.Error{Code: p.CodeInternal, Message: "fixture"}, false, ""},
		{"expired", fault(p.ErrConflict), true, "expired"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, r, now := eraseScreen(t, true)
				r.confirmErr = tc.err
				openErase(t, m)
				press(m, tea.KeyUp, false)
				press(m, tea.KeyEnter, false)
				confirm := press(m, tea.KeyEnter, false)
				if tc.expired {
					*now = r.preview.ExpiresAt
				}
				runErase(m, confirm)
				o := slot[eraseSlot](m).flow.state.Outcome
				if slot[eraseSlot](m).flow.state.Phase != parts.MemoryEraseOutcomePhase || o.Stopped != tc.want || len(o.Erased) != 0 || !slices.Equal(o.Remaining, r.preview.Keys) {
					t.Fatalf("outcome %+v", o)
				}
			})
		})
	}
}

func TestExpiredErasePreviewCannotConfirm(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r, _ := eraseScreen(t, true)
		m.now = time.Now
		r.preview.ExpiresAt = time.Now().Add(90 * time.Second)
		openErase(t, m)
		for range 100 {
			m.tickPending = false
			tick := m.elapsedTick()
			if tick == nil {
				break
			}
			m.Update(tick())
		}
		if !time.Now().Equal(r.preview.ExpiresAt) {
			t.Fatalf("timer stopped %v before expiry", r.preview.ExpiresAt.Sub(time.Now()))
		}
		press(m, tea.KeyUp, false)
		press(m, tea.KeyEnter, false)
		if slot[eraseSlot](m).flow != nil || len(r.confirms) != 0 {
			t.Fatal("expired preview armed or confirmed")
		}
	})
	synctest.Test(t, func(t *testing.T) {
		m, r, now := eraseScreen(t, true)
		openErase(t, m)
		press(m, tea.KeyUp, false)
		press(m, tea.KeyEnter, false)
		*now = r.preview.ExpiresAt
		if press(m, tea.KeyEnter, false) != nil || slot[eraseSlot](m).flow != nil || len(r.confirms) != 0 {
			t.Fatal("armed preview confirmed after expiry")
		}
	})
}

func TestErasePreviewFaultsShowNoCard(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		kept func(parts.MemoryEraseLabels) string
	}{
		{"not-found", &p.Error{Code: p.CodeBiv, Message: "fixture", Data: &p.ErrorData{Kind: p.ErrNotFound}}, func(c parts.MemoryEraseLabels) string { return c.NothingToErase }},
		{"other", errors.New("lost"), func(c parts.MemoryEraseLabels) string { return c.Unavailable }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, r, _ := eraseScreen(t, true)
				r.previewErr = tc.err
				openErase(t, m)
				if slot[eraseSlot](m).flow != nil || m.card(20) != nil || m.notice != tc.kept(m.frame.Copy.MemoryErase) {
					t.Fatalf("flow %v notice %q", slot[eraseSlot](m).flow, m.notice)
				}
			})
		})
	}
}

func TestEraseMarkerNeedsTheFeatureAndANewTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, r, _ := eraseScreen(t, false)
		openErase(t, m)
		if slot[eraseSlot](m).flow != nil || len(r.refs) != 0 {
			t.Fatal("flow opened without memory control")
		}
		r.available = true
		m.Update(submitResult{result: eraseMarker, incarnation: m.state.Incarnation})
		if slot[eraseSlot](m).flow != nil {
			t.Fatal("a steer opened the flow")
		}
		openErase(t, m)
		m.Update(conn.Event{Disconnected: errors.New("lost")})
		if slot[eraseSlot](m).flow != nil {
			t.Fatal("flow survived the connection drop")
		}
	})
}

func TestStoppedNoticeIsSuppressedForTheEraseTurn(t *testing.T) {
	for _, tc := range []struct {
		turn p.TurnID
		want actionKind
	}{{"erase-turn", ""}, {"other-turn", workStopped}} {
		t.Run(string(tc.turn), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, _, _ := eraseScreen(t, true)
				openErase(t, m)
				m.action, m.stopTarget, m.stopSession = stopRequested, tc.turn, m.state.Incarnation
				var s view.State
				s.LastTerminal.ID, s.LastTerminal.State = tc.turn, p.TurnStopped
				m.Update(s)
				if m.action != tc.want || m.stopTarget != "" {
					t.Fatalf("action %q target %q", m.action, m.stopTarget)
				}
			})
		})
	}
}
