package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

const listPrompt = "what do you remember?"

func (f *memoryLife) newThread(t *testing.T) p.ThreadID {
	t.Helper()
	f.n++
	th, err := f.s.Start(f.tctx, f.task, p.ThreadStartParams{Workspace: f.ws, Attendance: p.Attended, RequestKey: fmt.Sprint("thread-", f.n)})
	if err != nil {
		t.Fatal(err)
	}
	return th.Thread.ID
}

func (f *memoryLife) turnIn(t *testing.T, thread p.ThreadID, text string) (core.Run, uint64) {
	t.Helper()
	f.n++
	result, err := f.s.StartTurn(f.tctx, f.task, p.TurnStartParams{RequestKey: fmt.Sprint(f.n), Thread: thread, Text: text, InputSource: p.InputTyped})
	if err != nil {
		t.Fatal(err)
	}
	return f.awaitTurn(t, core.RunID(result.Turn.ID), text)
}

func (f *memoryLife) save(t *testing.T, r core.Run, seq uint64, id, value string) (p.MemoryControlNote, memory.Source) {
	t.Helper()
	saved, err := f.m.Save(f.tctx, f.task, change(r, seq, id, value, 0))
	if err != nil {
		t.Fatal(id, err)
	}
	entry, err := f.s.Engine.Memory.Get(memory.Key{Scope: "user", ID: id})
	if err != nil {
		t.Fatal(err)
	}
	return saved, entry.Metadata.Sources[0]
}

func spanOf(r core.Run, seq uint64, source memory.Source, value string) memory.Source {
	c := change(r, seq, "", value, 0)
	source.Quote, source.Start, source.End = value, c.Start, c.End
	return source
}

func (f *memoryLife) apply(t *testing.T, r core.Run, change memory.Change) memory.Entry {
	t.Helper()
	entry, err := f.s.Engine.Memory.Apply(f.tctx, change, memory.Origin{Kind: "memory_policy", RunID: string(r.ID)})
	if err != nil {
		t.Fatal(change.ID, err)
	}
	return entry
}

func presumption(uid, state string, sessions []string, confirmed string, sources ...memory.Source) *memory.Metadata {
	return &memory.Metadata{V: memory.TypedVersion, Type: "preference", UID: uid, Kind: "inferred", State: state,
		Reason: "Seen in the owner's sessions", Presumption: &memory.Presumption{Sessions: sessions, ConfirmedIn: confirmed}, Sources: sources}
}

func listRef(r core.Run) p.MemoryControlRef {
	return p.MemoryControlRef{Turn: p.TurnID(r.ID), Scope: r.Request.MemoryScope}
}

func noteRef(r core.Run, n p.MemoryControlNote) p.MemoryControlRef {
	return p.MemoryControlRef{Turn: p.TurnID(r.ID), Scope: n.Scope}
}

func TestStartTurnMarksOnlyThePairedTypedListRequest(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		source     p.InputSource
		paired     bool
		marked     bool
	}{
		{"typed", listPrompt, p.InputTyped, true, true},
		{"typed-korean", "기억하는 거 보여 줘", p.InputTyped, true, true},
		{"typed-without-question-mark", "나에 대해 뭘 기억해", p.InputTyped, true, true},
		{"pasted", listPrompt, p.InputPasted, true, false},
		{"unpaired", listPrompt, p.InputTyped, false, false},
		{"one-thing", "do you remember the bug from yesterday?", p.InputTyped, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMemoryLife(t, tc.paired)
			q := p.TurnStartParams{RequestKey: "list", Thread: f.thread, Text: tc.text, InputSource: tc.source}
			out, err := f.s.StartTurn(f.tctx, f.task, q)
			if err != nil {
				t.Fatal(err)
			}
			r, _ := f.awaitTurn(t, core.RunID(out.Turn.ID), tc.text)
			want := ""
			if tc.marked {
				want = r.Request.MemoryScope
			}
			if out.MemoryList != want || tc.marked && (want != "all" || r.Request.AllowMemoryWrite) || out.MemoryErase != "" {
				t.Fatalf("list %q, scope %q, erase %q, memory write %t", out.MemoryList, r.Request.MemoryScope, out.MemoryErase, r.Request.AllowMemoryWrite)
			}
			again, err := f.s.StartTurn(f.tctx, f.task, q)
			if err != nil || again.Turn.ID != out.Turn.ID || again.MemoryList != out.MemoryList {
				t.Fatalf("replay %q %q: %v", again.Turn.ID, again.MemoryList, err)
			}
		})
	}
	t.Run("unattended", func(t *testing.T) {
		f := newMemoryLife(t, true)
		th, err := f.s.Start(f.tctx, f.task, p.ThreadStartParams{Workspace: f.ws, Attendance: p.Unattended, RequestKey: "unattended"})
		if err != nil {
			t.Fatal(err)
		}
		out, err := f.s.StartTurn(f.tctx, f.task, p.TurnStartParams{RequestKey: "list", Thread: th.Thread.ID, Text: listPrompt, InputSource: p.InputTyped})
		if out.MemoryList != "" {
			t.Fatalf("unattended turn marked %q (%v)", out.MemoryList, err)
		}
	})
	t.Run("user-scope", func(t *testing.T) {
		f := newMemoryLife(t, true)
		f.s.Policy = func(g turnpolicy.Grants, first bool, reads int) turnpolicy.Options {
			g.ReadWorkspaceMemory = false
			return turnpolicy.Interactive(g, first, reads)
		}
		r, seq := f.turnIn(t, f.thread, "Remember short paragraphs")
		saved, _ := f.save(t, r, seq, "preference-wording", "short paragraphs")
		q := p.TurnStartParams{RequestKey: "list", Thread: f.thread, Text: listPrompt, InputSource: p.InputTyped}
		out, err := f.s.StartTurn(f.tctx, f.task, q)
		if err != nil || out.MemoryList != "user" {
			t.Fatalf("list %q: %v", out.MemoryList, err)
		}
		f.awaitTurn(t, core.RunID(out.Turn.ID), listPrompt)
		if again, err := f.s.StartTurn(f.tctx, f.task, q); err != nil || again.MemoryList != "user" {
			t.Fatalf("replay %q: %v", again.MemoryList, err)
		}
		listed, err := f.m.Remembered(f.tctx, f.task, p.MemoryControlRef{Turn: out.Turn.ID, Scope: out.MemoryList})
		if err != nil || len(listed.Notes) != 1 || listed.Notes[0].MemoryControlKey != saved.MemoryControlKey {
			t.Fatalf("listed %+v: %v", listed, err)
		}
		if _, err := f.m.Remembered(f.tctx, f.task, p.MemoryControlRef{Turn: out.Turn.ID, Scope: "all"}); !errors.Is(err, control.ErrForbidden) {
			t.Fatalf("a wider scope than the turn's: %v", err)
		}
	})
}

func TestMemoryListShowsWhatARunUsesThenWhatWasForgotten(t *testing.T) {
	f := newMemoryLife(t, true)
	r, seq := f.turnIn(t, f.thread, "Remember serif fonts")
	f.save(t, r, seq, "preference-fonts", "serif fonts")
	er, _ := f.turn(t, "Erase saved notes", p.InputTyped)
	cut, err := f.m.Preview(f.tctx, f.task, ref(er))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.m.Confirm(f.mctx, f.manager, p.MemoryEraseConfirmation{SHA256: cut.SHA256}); err != nil {
		t.Fatal(err)
	}

	a, aseq := f.turnIn(t, f.thread, "Remember short paragraphs and tables")
	said, saidSource := f.save(t, a, aseq, "preference-wording", "short paragraphs")
	second := f.newThread(t)
	b, bseq := f.turnIn(t, second, "Remember numbered lists and tables")
	lists, listsSource := f.save(t, b, bseq, "preference-lists", "numbered lists")
	tablesA, tablesB := spanOf(a, aseq, saidSource, "tables"), spanOf(b, bseq, listsSource, "tables")
	sessions := []string{string(a.SessionID), string(b.SessionID)}
	f.apply(t, b, memory.Change{Key: memory.Key{Scope: "user", ID: "preference-tables"}, RequestID: "presumed", Content: "The owner prefers tables.",
		Metadata: presumption("m-"+strings.Repeat("b", 20), "active", sessions, sessions[1], tablesA, tablesB)})
	f.apply(t, b, memory.Change{Key: memory.Key{Scope: "user", ID: "preference-colors"}, RequestID: "held", Content: "The owner likes muted colors.",
		Metadata: presumption("m-"+strings.Repeat("c", 20), "held", sessions[:1], "", tablesA)})
	f.apply(t, a, memory.Change{Key: memory.Key{Scope: "user", ID: "fact-editor"}, RequestID: "seen", Content: "The project indents with tabs.",
		Metadata: &memory.Metadata{V: memory.TypedVersion, Type: "fact", UID: "m-" + strings.Repeat("d", 20), Kind: "observed", State: "active",
			Reason: "Seen in the project", Sources: []memory.Source{saidSource}}})
	dark := memory.Change{Key: memory.Key{Scope: "user", ID: "preference-dark"}, RequestID: "dark", Content: "dark theme",
		Metadata: &memory.Metadata{V: memory.TypedVersion, Type: "preference", UID: "m-" + strings.Repeat("e", 20), Kind: "explicit", State: "active",
			Reason: "Said once", Sources: []memory.Source{tablesA}}}
	written := f.apply(t, a, dark)
	dark.RequestID, dark.ExpectedRevision, dark.Content, dark.Retract = "contradicted", written.Revision, "", true
	dark.Metadata.Reason = "Contradicted by a later statement"
	contradicted := f.apply(t, a, dark)
	expires := time.Now().Add(24 * time.Hour)
	f.apply(t, a, memory.Change{Key: memory.Key{Scope: "workspace", Workspace: f.ws, ID: "handoff-next"}, RequestID: "handoff", Content: "Continue the report.",
		Metadata: &memory.Metadata{V: memory.TypedVersion, Type: "handoff", UID: "m-" + strings.Repeat("f", 20), Project: "p-" + strings.Repeat("a", 16),
			Kind: "observed", State: "active", Reason: "Left for the next session", ExpiresAt: &expires, Sources: []memory.Source{tablesA}}})

	l, _ := f.turnIn(t, second, listPrompt)
	if l.Request.MemoryScope != "all" {
		t.Fatalf("list turn scope %q", l.Request.MemoryScope)
	}
	forgot, err := f.m.Forget(f.tctx, f.task, p.MemoryControlForget{MemoryControlRef: noteRef(l, lists), ID: lists.ID, ExpectedRevision: lists.Revision})
	if err != nil || !forgot.Forgotten {
		t.Fatalf("forget from the list %+v: %v", forgot, err)
	}
	got, err := f.m.Remembered(f.tctx, f.task, listRef(l))
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		id, content, origin string
		evidence            []string
		onDemand, forgotten bool
	}
	var rows []row
	for _, n := range got.Notes {
		if n.Since == nil || n.Scope != "user" {
			t.Fatalf("note %+v", n)
		}
		rows = append(rows, row{n.ID, n.Content, n.Origin, n.Evidence, n.OnDemand, n.Forgotten})
	}
	want := []row{{said.ID, "short paragraphs", "said", nil, false, false},
		{"preference-tables", "The owner prefers tables.", "worked_out", []string{"tables", "tables"}, false, false},
		{"fact-editor", "The project indents with tabs.", "seen", nil, true, false},
		{lists.ID, "numbered lists", "said", nil, false, true}}
	if !slices.EqualFunc(rows, want, func(a, b row) bool {
		return a.id == b.id && a.content == b.content && a.origin == b.origin && slices.Equal(a.evidence, b.evidence) &&
			a.onDemand == b.onDemand && a.forgotten == b.forgotten
	}) {
		t.Fatalf("listed\n%+v\nwant\n%+v", rows, want)
	}

	notes, err := f.m.List(f.tctx, f.task, listRef(l))
	if err != nil {
		t.Fatal(err)
	}
	type before struct {
		p.MemoryControlKey
		Revision  uint64 `json:"revision"`
		Content   string `json:"content,omitempty"`
		Forgotten bool   `json:"forgotten,omitempty"`
	}
	var old []before
	for _, n := range notes.Notes {
		old = append(old, before{n.MemoryControlKey, n.Revision, n.Content, n.Forgotten})
	}
	current, err := json.Marshal(notes.Notes)
	if err != nil {
		t.Fatal(err)
	}
	if prior, err := json.Marshal(old); err != nil || string(current) != string(prior) || len(old) != 4 {
		t.Fatalf("listNotes %s, before %s (%v)", current, prior, err)
	}

	back, err := f.m.Restore(f.tctx, f.task, p.MemoryControlForget{MemoryControlRef: noteRef(l, lists), ID: lists.ID, ExpectedRevision: forgot.Revision})
	if err != nil || back.Forgotten || back.Content != "numbered lists" || back.Revision <= forgot.Revision {
		t.Fatalf("restore %+v: %v", back, err)
	}
	if _, err := f.m.Restore(f.tctx, f.task, p.MemoryControlForget{MemoryControlRef: noteRef(l, lists), ID: lists.ID, ExpectedRevision: back.Revision}); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("restoring a record that is not forgotten: %v", err)
	}
	if _, err := f.m.Restore(f.tctx, f.task, p.MemoryControlForget{MemoryControlRef: noteRef(l, lists), ID: contradicted.ID, ExpectedRevision: contradicted.Revision}); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("restoring a record retracted for another reason: %v", err)
	}
	other := service.WithAttendanceConnection(t.Context(), f.task)
	service.EnablePairing(other, nil)
	if _, err := f.m.Restore(other, f.task, p.MemoryControlForget{MemoryControlRef: noteRef(l, lists), ID: lists.ID, ExpectedRevision: back.Revision}); !errors.Is(err, control.ErrForbidden) {
		t.Fatalf("restore from another connection: %v", err)
	}
	if _, err := f.m.Forget(other, f.task, p.MemoryControlForget{MemoryControlRef: noteRef(l, lists), ID: lists.ID, ExpectedRevision: back.Revision}); !errors.Is(err, control.ErrForbidden) {
		t.Fatalf("forget from another connection: %v", err)
	}
}

func TestForgetAndRestoreCountTheWorkedOutRecordsTheySwitch(t *testing.T) {
	for _, tc := range []struct {
		threads, forget, restore int
	}{{2, 1, 1}, {3, 0, 0}} {
		t.Run(fmt.Sprint(tc.threads), func(t *testing.T) {
			f := newMemoryLife(t, true)
			var sources []memory.Source
			var sessions []string
			var first p.MemoryControlNote
			threads := []p.ThreadID{f.thread}
			for i := range tc.threads {
				if i > 0 {
					threads = append(threads, f.newThread(t))
				}
				r, seq := f.turnIn(t, threads[i], "Remember tables")
				saved, source := f.save(t, r, seq, fmt.Sprintf("preference-grid-%d", i), "tables")
				if i == 0 {
					first = saved
				}
				sources, sessions = append(sources, source), append(sessions, string(r.SessionID))
			}
			r, _ := f.turnIn(t, threads[0], listPrompt)
			f.apply(t, r, memory.Change{Key: memory.Key{Scope: "user", ID: "preference-tables"}, RequestID: "presumed", Content: "The owner prefers tables.",
				Metadata: presumption("m-"+strings.Repeat("b", 20), "active", sessions, sessions[1], sources...)})
			q := p.MemoryControlForget{MemoryControlRef: noteRef(r, first), ID: first.ID, ExpectedRevision: first.Revision}
			forgot, err := f.m.Forget(f.tctx, f.task, q)
			if err != nil || forgot.Affected != tc.forget {
				t.Fatalf("forget affected %d: %v", forgot.Affected, err)
			}
			if again, err := f.m.Forget(f.tctx, f.task, q); err != nil || again.Revision != forgot.Revision || again.Affected != 0 {
				t.Fatalf("retried forget %+v: %v", again, err)
			}
			q.ExpectedRevision = forgot.Revision
			back, err := f.m.Restore(f.tctx, f.task, q)
			if err != nil || back.Affected != tc.restore {
				t.Fatalf("restore affected %d: %v", back.Affected, err)
			}
		})
	}
}

type stoppingModel struct {
	turnFixture
	started chan struct{}
}

func (m stoppingModel) Complete(ctx context.Context, in provider.Input, emit func(string) error) (provider.Turn, error) {
	if last := in.Messages[len(in.Messages)-1]; last.Role == provider.User && last.Content == listPrompt {
		m.started <- struct{}{}
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}
	return provider.Turn{Text: "Done."}, nil
}

func TestForgetAndRestoreFromAStoppedListTurn(t *testing.T) {
	model := stoppingModel{started: make(chan struct{}, 1)}
	f := memoryLifeWithBackend(t, true, model)
	r, seq := f.turnIn(t, f.thread, "Remember short paragraphs")
	saved, _ := f.save(t, r, seq, "preference-wording", "short paragraphs")
	out, err := f.s.StartTurn(f.tctx, f.task, p.TurnStartParams{RequestKey: "list", Thread: f.thread, Text: listPrompt, InputSource: p.InputTyped})
	if err != nil || out.MemoryList == "" {
		t.Fatalf("list turn %+v: %v", out, err)
	}
	select {
	case <-model.started:
	case <-f.tctx.Done():
		t.Fatal(f.tctx.Err())
	}
	if _, err := f.s.Stop(f.tctx, f.task, p.TurnStopParams{RequestKey: "stop", Turn: out.Turn.ID}); err != nil {
		t.Fatal(err)
	}
	var list core.Run
	for {
		run, changed, err := f.s.Engine.Status(core.RunID(out.Turn.ID))
		if err != nil {
			t.Fatal(err)
		}
		if run.State != core.Running {
			list = run
			break
		}
		select {
		case <-changed:
		case <-f.tctx.Done():
			t.Fatal(f.tctx.Err())
		}
	}
	q := p.MemoryControlForget{MemoryControlRef: noteRef(list, saved), ID: saved.ID, ExpectedRevision: saved.Revision}
	forgot, err := f.m.Forget(f.tctx, f.task, q)
	if err != nil || !forgot.Forgotten {
		t.Fatalf("forget after stop %+v: %v", forgot, err)
	}
	q.ExpectedRevision = forgot.Revision
	if back, err := f.m.Restore(f.tctx, f.task, q); err != nil || back.Forgotten || back.Content != "short paragraphs" {
		t.Fatalf("restore after stop %+v: %v", back, err)
	}
}
