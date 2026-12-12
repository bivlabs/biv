package service_test

import (
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestStartTurnMarksOnlyThePairedTypedEraseRequest(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		source     p.InputSource
		paired     bool
		marked     bool
	}{
		{"typed", "기억 전부 지워 줘", p.InputTyped, true, true},
		{"typed-forget-form", "forget everything you remember", p.InputTyped, true, true},
		{"pasted", "기억 전부 지워 줘", p.InputPasted, true, false},
		{"undeclared-source", "기억 전부 지워 줘", "", true, false},
		{"unpaired", "기억 전부 지워 줘", p.InputTyped, false, false},
		{"other-text", "Remember my short answers", p.InputTyped, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMemoryLife(t, tc.paired)
			q := p.TurnStartParams{RequestKey: "erase", Thread: f.thread, Text: tc.text, InputSource: tc.source}
			out, err := f.s.StartTurn(f.tctx, f.task, q)
			if err != nil {
				t.Fatal(err)
			}
			r, _ := f.awaitTurn(t, core.RunID(out.Turn.ID), tc.text)
			want := ""
			if tc.marked {
				want = r.Request.MemoryScope
			}
			if out.MemoryErase != want || tc.marked && (want == "" || r.Request.AllowMemoryWrite) {
				t.Fatalf("marker %q, scope %q, memory write %t", out.MemoryErase, r.Request.MemoryScope, r.Request.AllowMemoryWrite)
			}
			again, err := f.s.StartTurn(f.tctx, f.task, q)
			if err != nil || again.Turn.ID != out.Turn.ID || again.MemoryErase != out.MemoryErase {
				t.Fatalf("replay %q %q: %v", again.Turn.ID, again.MemoryErase, err)
			}
		})
	}
	t.Run("unattended", func(t *testing.T) {
		f := newMemoryLife(t, true)
		th, err := f.s.Start(f.tctx, f.task, p.ThreadStartParams{Workspace: f.ws, Attendance: p.Unattended, RequestKey: "unattended"})
		if err != nil {
			t.Fatal(err)
		}
		out, err := f.s.StartTurn(f.tctx, f.task, p.TurnStartParams{RequestKey: "erase", Thread: th.Thread.ID, Text: "기억 전부 지워 줘", InputSource: p.InputTyped})
		if out.MemoryErase != "" {
			t.Fatalf("unattended turn marked %q (%v)", out.MemoryErase, err)
		}
	})
}
