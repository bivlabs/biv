package rpc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

type appEvidence struct {
	acts        atomic.Int32
	origin      atomic.Value
	clockOffset atomic.Int64
}

func matrixApp(t *testing.T, initial string, refs ...string) (matrixRun, *appEvidence) {
	t.Helper()
	t.Setenv("TMPDIR", "/private/tmp")
	ws := matrixDir(t)
	t.Setenv("HOME", ws)
	if err := os.WriteFile(filepath.Join(ws, "note"), []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	l, err := desktop.Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	e := new(appEvidence)
	e.origin.Store(initial)
	connectFixtureHelper(t, ctx, l, dir, func(m p.Message) (json.RawMessage, bool) {
		switch m.Method {
		case desktop.ListMethod:
			return []byte(`{"apps":[{"bundle_id":"example.notes","name":"Notes"},{"bundle_id":"example.paper","name":"Paper"}]}`), true
		case desktop.ResolveMethod:
			var a desktop.Action
			if err := json.Unmarshal(m.Params, &a); err != nil {
				t.Error(err)
			}
			data, err := json.Marshal(desktop.Target{BundleID: a.App, Role: "button", Title: a.Ref, Identifier: a.Ref, Origin: e.origin.Load().(string)})
			if err != nil {
				t.Error(err)
			}
			return data, true
		case desktop.ActMethod:
			e.acts.Add(1)
			return []byte(`{"applied":true}`), true
		}
		return nil, false
	})
	var calls []provider.ToolCall
	for i, ref := range refs {
		app := "example.notes"
		if named, control, ok := strings.Cut(ref, "/"); ok {
			app, ref = named, control
		}
		b, err := json.Marshal(desktop.Action{App: app, Ref: ref, Action: desktop.Press})
		if err != nil {
			t.Fatal(err)
		}
		calls = append(calls, provider.ToolCall{ID: ref + string(rune('a'+i)), Name: "computer_act", Arguments: b})
	}
	m := matrixStart(t, ws, p.Attended, core.Config{Helper: recordingHelper{l}, ExtHooks: allowApprovalHook{}, Clock: func() time.Time { return time.Now().Add(time.Duration(e.clockOffset.Load())) }}, calls...)
	return m, e
}

func (m matrixRun) answerPermission(t *testing.T, q p.Question) {
	t.Helper()
	invoke[p.QuestionResult](t, m.task, "question/answer", p.QuestionAnswerParams{RequestKey: q.ID, ID: q.ID, Revision: q.Revision, SHA256: q.SHA256, Answer: p.Answer{Choices: []string{"allow"}}})
}

func TestConsentMatrixRow4Attended(t *testing.T) {
	m, e := matrixApp(t, "https://other.example", "Send", "Post", "Pay", "Delete", "Pay", "Post")
	questions, approvals := 0, map[string]bool{}
	m.onQuestion = func(q p.Question) { questions++; m.answerPermission(t, q) }
	m.finish(t, func(a p.Approval) {
		if questions != 1 || approvals[a.ID] {
			t.Fatalf("questions=%d duplicate=%t", questions, approvals[a.ID])
		}
		approvals[a.ID] = true
		if len(approvals) == 6 {
			e.clockOffset.Store(int64(48 * time.Hour))
			rows, err := m.engine.Approvals(m.id)
			if err != nil || len(rows) != 6 || rows[5].State != "expired" {
				t.Fatalf("approvals=%v err=%v", rows, err)
			}
			return
		}
		d := p.DecisionApprove
		if len(approvals) == 5 {
			expectFault(t, m.task, "approval/decideProtected", p.ApprovalDecideParams{ID: a.ID, Revision: a.Revision, SHA256: a.SHA256, RequestKey: a.ID, Decision: p.DecisionApprove}, p.CodeBiv, "")
			d = p.DecisionDeny
		}
		m.decide(t, a, d)
	})
	if questions != 1 || len(approvals) != 6 || e.acts.Load() != 4 {
		t.Fatalf("questions=%d approvals=%d effects=%d", questions, len(approvals), e.acts.Load())
	}
}

func TestConsentMatrixRow5ScopedReuse(t *testing.T) {
	m, e := matrixApp(t, "", "Format", "Format", "example.paper/Format")
	questions := 0
	m.onQuestion = func(q p.Question) { questions++; m.answerPermission(t, q) }
	m.finish(t, func(a p.Approval) { t.Fatalf("unexpected approval %s", a.ID) })
	if questions != 2 || e.acts.Load() != 3 {
		t.Fatalf("questions=%d effects=%d", questions, e.acts.Load())
	}
}

func TestConsentMatrixRow7Subscription(t *testing.T) {
	for _, change := range []bool{false, true} {
		origin := provider.ChatAccountOrigin
		label := "initial"
		if change {
			origin = "https://other.example"
			label = "after-approval"
		}
		t.Run(label, func(t *testing.T) {
			m, e := matrixApp(t, origin, "Upgrade", "Subscribe")
			questions, approvals, refused := 0, 0, 0
			m.onQuestion = func(q p.Question) { questions++; m.answerPermission(t, q) }
			evs := m.finish(t, func(a p.Approval) {
				approvals++
				e.origin.Store("https://" + provider.ClaudeAccountHost)
				m.decide(t, a, p.DecisionApprove)
			})
			for _, ev := range evs {
				if msg := ev.Message; msg != nil && msg.IsError {
					var r struct{ Refused, Class string }
					if json.Unmarshal([]byte(msg.Content), &r) == nil && r.Refused == "not_available" && r.Class == "subscription_purchase" {
						refused++
					}
				}
			}
			want := 0
			if change {
				want = 1
			}
			if questions != 1 || approvals != want || refused != 2 || e.acts.Load() != 0 {
				t.Fatalf("questions=%d approvals=%d denied=%d effects=%d", questions, approvals, refused, e.acts.Load())
			}
		})
	}
}
