package rpc

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestTurnStartEraseMarkerPreviewsAndConfirmsOnDecisionConnection(t *testing.T) {
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f, e, _ := durableScreen(t, newScreens(t), core.Config{Directory: t.TempDir(), Credentials: attendanceCredentials(t), Backends: map[provider.Name]provider.Backend{provider.OpenAI: viewModel{complete: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "end"}, nil
	}}}})
	if _, err = e.Roster.SetDefault(ctx, &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"}); err != nil {
		t.Fatal(err)
	}
	peer := func(token string) viewPeer {
		c := attendancePeer(t, f)
		hello := decisionHello(token)
		invoke[p.InitializeResult](t, c, "session/initialize", hello)
		return c
	}
	keys := setupDecisionKeys(t, f, "one")
	task := peer(keys.Task.Token)
	q := invoke[p.ApprovalPairResult](t, task, "approval/pair", p.ApprovalPairParams{Workspace: ws})
	mgr := peer(p.PairingResponse(q.Challenge, ws, keys.Management.Token))
	th := invoke[p.ThreadResult](t, task, "thread/start", p.ThreadStartParams{Workspace: ws, RequestKey: "thread", Attendance: p.Attended})
	start := func(key, text string) (p.TurnResult, uint64) {
		t.Helper()
		r := invoke[p.TurnResult](t, task, "turn/start", p.TurnStartParams{Thread: th.Thread.ID, RequestKey: key, InputSource: p.InputTyped, Text: text})
		for {
			run, ch, err := e.Status(core.RunID(r.Turn.ID))
			if err != nil {
				t.Fatal(err)
			}
			if run.State != core.Running {
				_, ev, _, err := e.Snapshot(run.ID, 0)
				if err != nil {
					t.Fatal(err)
				}
				for _, v := range ev {
					if v.Owner != nil {
						return r, v.Sequence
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
	plain, seq := start("one", "Remember blue")
	if plain.MemoryErase != "" {
		t.Fatalf("ordinary turn marked %q", plain.MemoryErase)
	}
	saved := invoke[p.MemoryControlNote](t, task, "memory/saveNote", p.MemoryControlChange{MemoryControlRef: p.MemoryControlRef{Turn: plain.Turn.ID, Scope: "user"}, ID: "preference-color", Sequence: seq, Start: 9, End: 13})
	marked, _ := start("two", "기억 전부 지워 줘")
	if marked.MemoryErase == "" {
		t.Fatal("erase request not marked")
	}
	ref := p.MemoryControlRef{Turn: marked.Turn.ID, Scope: marked.MemoryErase}
	cut := invoke[p.MemoryErasePreview](t, task, "memory/previewErase", ref)
	notes := invoke[p.MemoryControlList](t, task, "memory/listNotes", ref)
	if len(cut.Keys) != 1 || cut.Keys[0] != saved.MemoryControlKey ||
		!slices.ContainsFunc(notes.Notes, func(n p.MemoryControlNote) bool { return n.MemoryControlKey == saved.MemoryControlKey }) {
		t.Fatalf("preview %+v notes %+v", cut, notes)
	}
	out := invoke[p.MemoryEraseOutcome](t, mgr, p.MemoryEraseConfirmMethod, p.MemoryEraseConfirmation{SHA256: cut.SHA256})
	if len(out.Erased) != 1 || out.Erased[0] != saved.MemoryControlKey || len(out.Remaining) != 0 || out.Stopped != "" {
		t.Fatal(out)
	}
}
