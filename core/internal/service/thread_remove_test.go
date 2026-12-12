package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/removal"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

type removalLife struct {
	*memoryLife
	r     *service.ThreadRemoval
	clock time.Time
}

func newRemovalLife(t *testing.T) *removalLife {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	f := &removalLife{memoryLife: newMemoryLife(t, true), clock: time.Now().UTC()}
	reg, err := removal.Open(f.removalDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reg.Close(); err != nil {
			t.Error(err)
		}
	})
	f.r = &service.ThreadRemoval{Threads: f.s, Registry: reg, Now: func() time.Time { return f.clock }}
	return f
}

func (f *removalLife) removalCall(t *testing.T, caller core.Run, action, words, conversation string) runtools.RemoveConversationResult {
	t.Helper()
	out, err := f.r.RemoveConversation(f.tctx, caller, "call", runtools.RemoveConversationArgs{Action: action, Words: words, Conversation: conversation})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *removalLife) removalNotes(t *testing.T) (a core.Run, caller p.ThreadID, c core.Run) {
	t.Helper()
	a, aseq := f.turnIn(t, f.thread, "Remember serif fonts and tables")
	_, fontsSource := f.save(t, a, aseq, "preference-fonts", "serif fonts")
	b, bseq := f.turnIn(t, f.newThread(t), "Remember numbered lists and tables")
	_, listsSource := f.save(t, b, bseq, "preference-lists", "numbered lists")
	sessions := []string{string(a.SessionID), string(b.SessionID)}
	f.apply(t, b, memory.Change{Key: memory.Key{Scope: "user", ID: "preference-tables"}, RequestID: "presumed", Content: "The owner prefers tables.",
		Metadata: presumption("m-"+strings.Repeat("b", 20), "active", sessions, sessions[1],
			spanOf(a, aseq, fontsSource, "tables"), spanOf(b, bseq, listsSource, "tables"))})
	caller = f.newThread(t)
	c, _ = f.turnIn(t, caller, listPrompt)
	return a, caller, c
}

func (f *removalLife) removalListed(t *testing.T, c core.Run) ([]string, []p.MemoryControlNote) {
	t.Helper()
	got, err := f.m.Remembered(f.tctx, f.task, listRef(c))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, n := range got.Notes {
		ids = append(ids, n.ID)
	}
	slices.Sort(ids)
	return ids, got.Notes
}

func (f *removalLife) removalRecall(t *testing.T, thread p.ThreadID) string {
	t.Helper()
	r, _ := f.turnIn(t, thread, "Which serif fonts and tables, numbered lists?")
	_, events, _, err := f.s.Engine.Snapshot(r.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var recalled []core.Event
	for _, ev := range events {
		if ev.Kind == "memory_projection" || ev.Kind == "memory_bundle" {
			recalled = append(recalled, ev)
		}
	}
	data, err := json.Marshal(recalled)
	if err != nil || len(recalled) == 0 {
		t.Fatalf("recall %s: %v", data, err)
	}
	return string(data)
}

func (f *removalLife) removalView(thread p.ThreadID) (string, error) {
	cut, err := f.s.Cut(f.tctx, f.task, thread)
	if err != nil {
		return "", err
	}
	read, err := f.s.Read(f.tctx, f.task, p.ThreadReadParams{Thread: thread, Limit: 100}, cut)
	if err != nil {
		return "", err
	}
	parts, err := f.s.Export(f.tctx, f.task, cut)
	data, _ := json.Marshal([]any{read, parts})
	return string(data), err
}

func (f *removalLife) removalListsThread(t *testing.T, thread p.ThreadID) bool {
	t.Helper()
	list, err := f.s.List(f.tctx, f.task, p.ThreadListParams{Workspace: f.ws, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(list.Threads, func(th p.Thread) bool { return th.ID == thread })
}

func TestRemovalStepsNotesAsideAndBringsThemBack(t *testing.T) {
	f := newRemovalLife(t)
	a, caller, c := f.removalNotes(t)
	all := []string{"preference-fonts", "preference-lists", "preference-tables"}
	if got, _ := f.removalListed(t, c); !slices.Equal(got, all) {
		t.Fatalf("listed before %v", got)
	}
	before, err := f.removalView(f.thread)
	if err != nil {
		t.Fatal(err)
	}
	if recall := f.removalRecall(t, caller); !strings.Contains(recall, "preference-fonts") {
		t.Fatalf("recall before holds no note of A: %s", recall)
	}

	out := f.removalCall(t, c, runtools.RemoveRemove, "Remember serif fonts and tables", "")
	until := f.clock.Add(removal.Keep)
	if !out.Done || out.NotesAside != 1 || out.Until == nil || !out.Until.Equal(until) || out.Conversation == nil || out.Conversation.ID != string(f.thread) {
		t.Fatalf("remove = %+v", out)
	}
	if got, _ := f.removalListed(t, c); !slices.Equal(got, []string{"preference-lists", "preference-tables"}) {
		t.Fatalf("listed while removed %v", got)
	}
	if _, err := f.s.Engine.ReadMemory(f.tctx, memory.Key{Scope: "user", ID: "preference-fonts"}); !errors.Is(err, memory.ErrNotFound) {
		t.Fatalf("a note standing only on A reads as %v", err)
	}
	if _, err := f.removalView(f.thread); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("read or export of A: %v", err)
	}
	if f.removalListsThread(t, f.thread) {
		t.Fatal("A is still listed")
	}
	found, err := service.ThreadSearch{Threads: f.s}.Search(f.tctx, f.task, p.ThreadSearchParams{Workspace: f.ws, Query: "serif"})
	if err != nil || slices.ContainsFunc(found.Matches, func(m p.ThreadMatch) bool { return m.Thread == f.thread }) {
		t.Fatalf("search still finds A: %+v %v", found, err)
	}
	if _, err := os.Stat(filepath.Join(f.removalDir, "runs", string(a.ID)+".jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("A's journal is still in runs/: %v", err)
	}
	recall := f.removalRecall(t, caller)
	if strings.Contains(recall, "preference-fonts") || !strings.Contains(recall, "preference-tables") {
		t.Fatalf("recall while removed: %s", recall)
	}

	f.clock = until.Add(-time.Minute)
	back := f.removalCall(t, c, runtools.RemoveRestore, "Remember serif fonts and tables", "")
	if !back.Done || back.NotesBack != 1 {
		t.Fatalf("restore = %+v", back)
	}
	if got, _ := f.removalListed(t, c); !slices.Equal(got, all) {
		t.Fatalf("listed after restore %v", got)
	}
	if recall := f.removalRecall(t, caller); !strings.Contains(recall, "preference-fonts") {
		t.Fatalf("recall after restore: %s", recall)
	}
	after, err := f.removalView(f.thread)
	if err != nil || after != before {
		t.Fatalf("A came back changed (%v)\nbefore %s\nafter  %s", err, before, after)
	}
}

func TestRemovalDeletesForGoodWithTheNotesOnlyItHeld(t *testing.T) {
	f := newRemovalLife(t)
	a, _, c := f.removalNotes(t)
	if out := f.removalCall(t, c, runtools.RemoveRemove, "Remember serif fonts and tables", ""); !out.Done {
		t.Fatalf("remove = %+v", out)
	}
	f.clock = f.clock.Add(removal.Keep)
	if err := f.r.Sweep(f.tctx); err != nil {
		t.Fatal(err)
	}
	if entry, err := f.s.Engine.Memory.Get(memory.Key{Scope: "user", ID: "preference-fonts"}); err != nil || !entry.Erased {
		t.Fatalf("the note standing only on A: %+v %v", entry, err)
	}
	ids, notes := f.removalListed(t, c)
	if !slices.Equal(ids, []string{"preference-lists", "preference-tables"}) {
		t.Fatalf("listed after deletion %v", ids)
	}
	for _, path := range []string{filepath.Join(f.removalDir, "runs", string(a.ID)+".jsonl"), filepath.Join(f.removalDir, "removed", string(a.ID)+".jsonl")} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: %v", path, err)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(f.removalDir, "removed")); err != nil || len(entries) != 1 {
		t.Fatalf("removed/ holds %v: %v", entries, err)
	}
	if out := f.removalCall(t, c, runtools.RemoveRestore, "Remember serif fonts and tables", ""); out.Done || out.Refused != runtools.RemoveNotFound {
		t.Fatalf("restore after deletion = %+v", out)
	}
	if got := f.r.Removals(); len(got) != 1 || got[0].Thread != f.thread || got[0].State != p.ThreadRemovedDeleted {
		t.Fatalf("removals for a screen that was closed: %+v", got)
	}
	for _, n := range notes {
		forgot, err := f.m.Forget(f.tctx, f.task, p.MemoryControlForget{MemoryControlRef: noteRef(c, n), ID: n.ID, ExpectedRevision: n.Revision})
		if err != nil || !forgot.Forgotten {
			t.Fatalf("forget %s: %+v %v", n.ID, forgot, err)
		}
	}
}

func TestRemovalEraseAllReachesNotesThatSteppedAside(t *testing.T) {
	f := newRemovalLife(t)
	_, caller, c := f.removalNotes(t)
	if out := f.removalCall(t, c, runtools.RemoveRemove, "Remember serif fonts and tables", ""); !out.Done || out.NotesAside != 1 {
		t.Fatalf("remove = %+v", out)
	}
	er, _ := f.turnIn(t, caller, "Erase saved notes")
	cut, err := f.m.Preview(f.tctx, f.task, ref(er))
	isFonts := func(k p.MemoryControlKey) bool { return k.ID == "preference-fonts" }
	if err != nil || !slices.ContainsFunc(cut.Keys, isFonts) || cut.Unreachable == 0 {
		t.Fatalf("erase scope %+v: %v", cut, err)
	}
	done, err := f.m.Confirm(f.mctx, f.manager, p.MemoryEraseConfirmation{SHA256: cut.SHA256})
	if err != nil || done.Stopped != "" || !slices.ContainsFunc(done.Erased, isFonts) {
		t.Fatalf("erase %+v: %v", done, err)
	}
	back := f.removalCall(t, c, runtools.RemoveRestore, "Remember serif fonts and tables", "")
	if !back.Done || back.NotesBack != 0 {
		t.Fatalf("restore after erasing everything = %+v", back)
	}
	if entry, err := f.s.Engine.Memory.Get(memory.Key{Scope: "user", ID: "preference-fonts"}); err != nil || !entry.Erased {
		t.Fatalf("the note came back: %+v %v", entry, err)
	}
	if ids, _ := f.removalListed(t, c); slices.Contains(ids, "preference-fonts") {
		t.Fatalf("listed after restore %v", ids)
	}
	recall := f.removalRecall(t, caller)
	var events []struct {
		Bundle *struct{ Entries []struct{ ID string } }
		Memory *struct{ Entries []struct{ ID string } }
	}
	if err := json.Unmarshal([]byte(recall), &events); err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		var entries []struct{ ID string }
		if ev.Bundle != nil {
			entries = append(entries, ev.Bundle.Entries...)
		}
		if ev.Memory != nil {
			entries = append(entries, ev.Memory.Entries...)
		}
		if slices.ContainsFunc(entries, func(e struct{ ID string }) bool { return e.ID == "preference-fonts" }) {
			t.Fatalf("recalled after restore: %s", recall)
		}
	}
}

func TestRemovalDeleteNowActsOnlyOnAnOfferedConversation(t *testing.T) {
	f := newRemovalLife(t)
	a, _, c := f.removalNotes(t)
	offered := f.removalCall(t, c, runtools.RemoveDeleteNow, "Remember serif fonts and tables", "")
	if offered.Done || len(offered.Candidates) != 1 || offered.Candidates[0].ID != string(f.thread) || !f.removalListsThread(t, f.thread) {
		t.Fatalf("delete_now with words = %+v", offered)
	}
	if out := f.removalCall(t, c, runtools.RemoveDeleteNow, "", "never-offered"); out.Done || out.Refused != runtools.RemoveNotOffered {
		t.Fatalf("an id never offered = %+v", out)
	}
	if title := f.r.OfferedTitle(c, string(f.thread)); title == "" {
		t.Fatal("the approval has no title to show")
	}
	gone := f.removalCall(t, c, runtools.RemoveDeleteNow, "", string(f.thread))
	if !gone.Done || gone.NotesDeleted != 1 {
		t.Fatalf("delete_now = %+v", gone)
	}
	if _, err := f.removalView(f.thread); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("read after deletion: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.removalDir, "runs", string(a.ID)+".jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal after deletion: %v", err)
	}
	if ids, _ := f.removalListed(t, c); !slices.Equal(ids, []string{"preference-lists", "preference-tables"}) {
		t.Fatalf("listed after deletion %v", ids)
	}
}

func TestRemovalOfTheSameTitleOffersCandidatesAndRemovesNone(t *testing.T) {
	f := newRemovalLife(t)
	x, y := f.newThread(t), f.newThread(t)
	f.turnIn(t, x, "Plan the trip")
	f.turnIn(t, y, "Plan the trip")
	c, _ := f.turnIn(t, f.thread, listPrompt)
	out := f.removalCall(t, c, runtools.RemoveRemove, "plan  the TRIP", "")
	if out.Done || len(out.Candidates) != 2 || !f.removalListsThread(t, x) || !f.removalListsThread(t, y) {
		t.Fatalf("same title = %+v", out)
	}
}

func TestRemovalRefusesWhatIsInUseOrRunning(t *testing.T) {
	f := newRemovalLife(t)
	c, _ := f.turnIn(t, f.thread, listPrompt)
	if out := f.removalCall(t, c, runtools.RemoveRemove, listPrompt, ""); out.Done || out.Refused != runtools.RemoveInUse {
		t.Fatalf("the conversation in use = %+v", out)
	}

	other, cancel := context.WithCancel(t.Context())
	defer cancel()
	screen := service.WithAttendanceConnection(other, f.task)
	th, err := f.s.Start(screen, f.task, p.ThreadStartParams{Workspace: f.ws, Attendance: p.Attended, RequestKey: "other-screen"})
	if err != nil {
		t.Fatal(err)
	}
	started, err := f.s.StartTurn(screen, f.task, p.TurnStartParams{RequestKey: "other", Thread: th.Thread.ID, Text: "Draw the map", InputSource: p.InputTyped})
	if err != nil {
		t.Fatal(err)
	}
	f.awaitTurn(t, core.RunID(started.Turn.ID), "Draw the map")
	if out := f.removalCall(t, c, runtools.RemoveRemove, "Draw the map", ""); out.Done || out.Refused != runtools.RemoveInUse {
		t.Fatalf("open on another screen = %+v", out)
	}

	busy := f.newThread(t)
	run, err := f.s.StartTurn(f.tctx, f.task, p.TurnStartParams{RequestKey: "busy", Thread: busy, Text: "Forget violet paper", InputSource: p.InputTyped})
	if err != nil {
		t.Fatal(err)
	}
	out := f.removalCall(t, c, runtools.RemoveRemove, "Forget violet paper", "")
	f.forgetRevision <- 1
	for {
		r, changed, err := f.s.Engine.Status(core.RunID(run.Turn.ID))
		if err != nil || r.State != core.Running {
			break
		}
		select {
		case <-changed:
		case <-f.tctx.Done():
			t.Fatal(f.tctx.Err())
		}
	}
	if out.Done || out.Refused != runtools.RemoveRunning || !f.removalListsThread(t, busy) {
		t.Fatalf("a running conversation = %+v", out)
	}
}

func TestRemovalKeepsAnOriginalWhileAContinuationCanComeBack(t *testing.T) {
	f := newRemovalLife(t)
	a, _ := f.turnIn(t, f.thread, "Remember serif fonts and tables")
	c, _ := f.turnIn(t, f.newThread(t), listPrompt)
	const original = "Remember serif fonts and tables"
	fork, err := f.s.Fork(f.tctx, f.task, p.ThreadForkParams{RequestKey: "fork", Thread: f.thread, AfterTurn: p.TurnID(a.ID), Attendance: p.Attended})
	if err != nil {
		t.Fatal(err)
	}
	if out := f.removalCall(t, c, runtools.RemoveRemove, original, ""); out.Done || out.Refused != runtools.RemoveRead {
		t.Fatalf("read by a reserved continuation = %+v", out)
	}
	f.turnIn(t, fork.Thread.ID, "Continue with zebra stripes")
	if out := f.removalCall(t, c, runtools.RemoveRemove, original, ""); out.Done || out.Refused != runtools.RemoveRead {
		t.Fatalf("read by a live continuation = %+v", out)
	}
	if out := f.removalCall(t, c, runtools.RemoveRemove, "zebra", ""); !out.Done || out.Conversation.ID != string(fork.Thread.ID) {
		t.Fatalf("remove the continuation = %+v", out)
	}
	if out := f.removalCall(t, c, runtools.RemoveRemove, original, ""); out.Done || out.Refused != runtools.RemoveRead {
		t.Fatalf("read by a removed continuation = %+v", out)
	}
	if out := f.removalCall(t, c, runtools.RemoveFind, original, ""); len(out.Candidates) != 1 {
		t.Fatalf("find = %+v", out)
	}
	if out := f.removalCall(t, c, runtools.RemoveDeleteNow, "", string(f.thread)); out.Done || out.Refused != runtools.RemoveRead {
		t.Fatalf("delete the original of a removed continuation = %+v", out)
	}
	if out := f.removalCall(t, c, runtools.RemoveDeleteNow, "", string(fork.Thread.ID)); !out.Done {
		t.Fatalf("delete the continuation = %+v", out)
	}
	if out := f.removalCall(t, c, runtools.RemoveRemove, original, ""); !out.Done {
		t.Fatalf("remove the original once nothing reads it = %+v", out)
	}
}
