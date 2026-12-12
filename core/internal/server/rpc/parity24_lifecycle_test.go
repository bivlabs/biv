package rpc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/turnvcs"
	"github.com/bivlabs/biv/core/internal/vcs"
	p "github.com/bivlabs/biv/core/protocol"
)

func parityContinue(t *testing.T) {
	model := &parityModel{reply: func(_ context.Context, in provider.Input, n int) (provider.Turn, error) {
		if n == 1 && in.Messages[len(in.Messages)-1].Content == "choose" {
			return parityCall("ask_user", `{"title":"Choice","prompt":"Choose","required":true,"options":[]}`), nil
		}
		return provider.Turn{Text: "42"}, nil
	}}
	s := parityServer(t, core.Config{}, model)
	s.both(t, func(t *testing.T, v paritySide) {
		id := v.start(t, "source", "choose")
		e := v.event(t, id, 0, func(e core.Event) bool { return e.Question != nil })
		a := p.QuestionAnswerParams{ID: e.Question.ID, Revision: e.Sequence, SHA256: e.Question.SHA256,
			RequestKey: e.Question.ID, Answer: p.Answer{Text: "first-choice"}}
		invoke[p.QuestionResult](t, v.peer, "question/answer", a)
		if v.mode == p.Unattended {
			q := p.TurnResumeParams{Turn: id, Mode: p.ResumeContinue, RequestKey: "claim"}
			for range 2 {
				r := invoke[p.TurnReceipt](t, v.peer, p.TurnReceiptMethod, q)
				if r.Turn != id || r.Thread != v.thread || r.Outcome != p.RunDone {
					t.Fatal("wrong continuation", r.Outcome)
				}
			}
		}
		c := v.cut(t, id)
		if len(c.inputs) != 2 || c.State != core.Completed {
			t.Fatal("duplicate or absent continuation", len(c.inputs), c.State)
		}
		v = v.followup(t, id)
		next := v.cut(t, v.start(t, "next", "next-input"))
		if next.ID == c.ID || next.Request.Prompt != "next-input" || next.State != core.Completed {
			t.Fatal("follow-up not a separate turn")
		}
		if v.mode == p.Unattended && (next.Request.Fork == nil || next.Request.Fork.RunID != c.ID || next.Request.OwnerInput != nil) {
			t.Fatal("follow-up lost lineage")
		}
		for _, ev := range next.events {
			if ev.Answer != nil {
				t.Fatal("new prompt recorded as an answer")
			}
		}
	})
}

func parityStop(t *testing.T) {
	s := parityServer(t, core.Config{}, &parityModel{reply: func(ctx context.Context, _ provider.Input, _ int) (provider.Turn, error) {
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}})
	s.both(t, func(t *testing.T, v paritySide) {
		id := v.start(t, "running", "wait")
		start := func(key, owner string) string {
			t.Helper()
			r, err := s.engine.Processes.Start(t.Context(), processes.Owner{RunID: owner, Workspace: v.ws},
				processes.Start{RequestID: string(v.mode) + key, Argv: []string{"/bin/cat"}, Keep: true})
			if err != nil {
				t.Fatal(err)
			}
			return r.ID
		}
		owned, other := start("own", string(id)), start("unrelated", "owner-shell")
		if v.mode == p.Attended {
			q := p.FolderStopParams{Workspace: v.ws, RequestKey: "folder-cut"}
			out := invoke[p.FolderStopResult](t, v.peer, p.FolderStopMethod, q)
			if !slices.Equal(out.Cancelled, []p.TurnID{id}) || !slices.Equal(out.Processes, []p.ProcessID{p.ProcessID(owned)}) {
				t.Fatal(out)
			}
		} else {
			q := p.TurnStopParams{Turn: id, RequestKey: "tree-cut"}
			for range 2 {
				if out := invoke[p.TurnResult](t, v.peer, "turn/stop", q); out.Turn.ID != id || out.Turn.State != p.TurnStopped {
					t.Fatal("stop did not settle")
				}
			}
			res := invoke[p.TurnResumeResult](t, v.peer, p.TurnResumeMethod, p.TurnResumeParams{Turn: id, Mode: p.ResumeObserve})
			if res.Receipt == nil || !slices.Equal(res.Receipt.StoppedTurns, []p.TurnID{id}) ||
				!slices.Equal(res.Receipt.StoppedProcesses, []p.ProcessID{p.ProcessID(owned)}) || v.receipt(t, id).Outcome != p.RunCancelled {
				t.Fatal("wrong stop targets", res.Receipt)
			}
		}
		for key, want := range map[string]processes.State{owned: processes.Cancelled, other: processes.Running} {
			got, _, err := s.engine.Processes.Status(key)
			if err != nil || got.State != want {
				t.Fatal(key, got.State, err)
			}
		}
		if err := s.engine.Processes.Cancel(other); err != nil {
			t.Fatal(err)
		}
	})
}

func parityUndo(t *testing.T) {
	var cfg core.Config
	turnvcs.Bind(&cfg, vcs.New())
	var target p.TurnID
	s := parityServer(t, cfg, &parityModel{reply: func(_ context.Context, _ provider.Input, n int) (provider.Turn, error) {
		switch n {
		case 1:
			return parityBrief(), nil
		case 2:
			if target == "" {
				return parityCall("write_file", `{"path":"result","content":"stored"}`), nil
			}
			return parityCall("undo_changes", fmt.Sprintf(`{"turn_id":%q}`, target)), nil
		}
		return provider.Turn{Text: "42"}, nil
	}})
	s.both(t, func(t *testing.T, v paritySide) {
		target = ""
		made := v.start(t, "make", "record")
		v.cut(t, made)
		verifyOriginal(t, filepath.Join(v.ws, "result"), "stored")
		target = made
		v = v.followup(t, made)
		if err := os.WriteFile(filepath.Join(v.ws, "independent"), []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		c := v.cut(t, v.start(t, "undo", "undo the previous change"))
		var restored bool
		for _, e := range c.events {
			if u := e.TurnUndo; u != nil {
				restored = u.Target == core.RunID(made) && u.Commit != "" && slices.Equal(u.Files, []string{"result"}) && len(u.Conflicts) == 0
			}
		}
		if _, err := os.Stat(filepath.Join(v.ws, "result")); !os.IsNotExist(err) || !restored {
			t.Fatal("undo did not restore only the eligible file", c.tool(t, "undo_changes").Content)
		}
		verifyOriginal(t, filepath.Join(v.ws, "independent"), "keep")
		target = p.TurnID(c.ID)
		v.cut(t, v.start(t, "restore", "restore the previous file"))
		verifyOriginal(t, filepath.Join(v.ws, "result"), "stored")
		if err := os.WriteFile(filepath.Join(v.ws, "result"), []byte("subsequent edit"), 0600); err != nil {
			t.Fatal(err)
		}
		target = made
		conflict := v.cut(t, v.start(t, "retry-undo", "undo the original change"))
		verifyOriginal(t, filepath.Join(v.ws, "result"), "subsequent edit")
		if !slices.ContainsFunc(conflict.events, func(e core.Event) bool {
			return e.TurnUndo != nil && e.TurnUndo.Commit == "" && slices.Equal(e.TurnUndo.Conflicts, []string{"result"})
		}) {
			t.Fatal("missing conflict record")
		}
	})
}
