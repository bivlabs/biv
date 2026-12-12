package rpc

import (
	"context"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
	"path/filepath"
	"testing"
	"time"
)

func TestOnlyPreviewPairConfirmsMemoryErasure(t *testing.T) {
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f, e, _ := durableScreen(t, newScreens(t), core.Config{Directory: t.TempDir(), Credentials: attendanceCredentials(t), Backends: map[provider.Name]provider.Backend{provider.OpenAI: viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "end"}, nil
	}}}})
	_, err = e.Roster.SetDefault(ctx, &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	peer := func(token string) viewPeer {
		c := attendancePeer(t, f)
		hello := decisionHello(token)
		invoke[p.InitializeResult](t, c, "session/initialize", hello)
		return c
	}
	pair := func(name string) (viewPeer, viewPeer) {
		keys := setupDecisionKeys(t, f, name)
		task := peer(keys.Task.Token)
		q := invoke[p.ApprovalPairResult](t, task, "approval/pair", p.ApprovalPairParams{Workspace: ws})
		return task, peer(p.PairingResponse(q.Challenge, ws, keys.Management.Token))
	}
	task, mgr := pair("one")
	_, other := pair("two")
	th := invoke[p.ThreadResult](t, task, "thread/start", p.ThreadStartParams{Workspace: ws, RequestKey: "thread", Attendance: p.Attended})
	turn := func(key, text string) (p.MemoryControlRef, uint64) {
		t.Helper()
		r := invoke[p.TurnResult](t, task, "turn/start", p.TurnStartParams{Thread: th.Thread.ID, RequestKey: key, InputSource: p.InputTyped, Text: text})
		id := core.RunID(r.Turn.ID)
		for {
			run, ch, err := e.Status(id)
			if err != nil {
				t.Fatal(err)
			}
			if run.State != core.Running {
				_, ev, _, err := e.Snapshot(id, 0)
				if err != nil {
					t.Fatal(err)
				}
				for _, v := range ev {
					if v.Owner != nil {
						return p.MemoryControlRef{Turn: r.Turn.ID, Scope: "user"}, v.Sequence
					}
				}
				t.Fatal("missing owner event")
			}
			select {
			case <-ch:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	ref, seq := turn("one", "Remember blue")
	saved := invoke[p.MemoryControlNote](t, task, "memory/saveNote", p.MemoryControlChange{MemoryControlRef: ref, ID: "preference-color", Sequence: seq, Start: 9, End: 13})
	if saved.Revision == 0 {
		t.Fatal(saved)
	}
	listed, _ := turn("list", "what do you remember?")
	got := invoke[p.MemoryControlList](t, task, "memory/listRemembered", listed)
	if len(got.Notes) != 1 || got.Notes[0].MemoryControlKey != saved.MemoryControlKey || got.Notes[0].Origin != "said" {
		t.Fatal(got)
	}
	expectFault(t, mgr, "memory/listRemembered", listed, p.CodeBiv, p.ErrRefused)
	forgot := invoke[p.MemoryControlNote](t, task, "memory/forgetNote", p.MemoryControlForget{MemoryControlRef: listed, ID: saved.ID, ExpectedRevision: saved.Revision})
	back := invoke[p.MemoryControlNote](t, task, "memory/restoreNote", p.MemoryControlForget{MemoryControlRef: listed, ID: saved.ID, ExpectedRevision: forgot.Revision})
	if !forgot.Forgotten || back.Forgotten || back.Revision <= forgot.Revision {
		t.Fatal(forgot, back)
	}
	unmarked := p.MemoryControlForget{MemoryControlRef: listed, ID: saved.ID, ExpectedRevision: back.Revision}
	expectFault(t, task, "memory/keepNote", unmarked, p.CodeBiv, p.ErrConflict)
	expectFault(t, mgr, "memory/keepNote", unmarked, p.CodeBiv, p.ErrRefused)
	ref, _ = turn("two", "Erase saved notes")
	cut := invoke[p.MemoryErasePreview](t, task, "memory/previewErase", ref)
	confirm := p.MemoryEraseConfirmation{SHA256: cut.SHA256}
	expectFault(t, task, p.MemoryEraseConfirmMethod, confirm, p.CodeBiv, "")
	expectFault(t, other, p.MemoryEraseConfirmMethod, confirm, p.CodeBiv, p.ErrConflict)
	expectFault(t, mgr, "memory/listNotes", ref, p.CodeBiv, p.ErrRefused)
	expectFault(t, mgr, p.MemoryEraseConfirmMethod, p.MemoryEraseConfirmation{SHA256: "changed"}, p.CodeBiv, p.ErrConflict)
	out := invoke[p.MemoryEraseOutcome](t, mgr, p.MemoryEraseConfirmMethod, confirm)
	if len(out.Erased) != 1 || out.Erased[0] != saved.MemoryControlKey || len(out.Remaining) != 0 {
		t.Fatal(out)
	}
	expectFault(t, mgr, p.MemoryEraseConfirmMethod, confirm, p.CodeBiv, p.ErrConflict)
}
