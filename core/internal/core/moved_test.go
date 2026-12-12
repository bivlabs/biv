package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/vcs"
)

const movedHead = "1111111111111111111111111111111111111111"

type movedScript struct {
	mu      sync.Mutex
	calls   map[string]string
	inputs  []string
	results map[string]provider.Message
}

func (s *movedScript) backend() backend {
	return backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		var said []string
		for _, m := range in.Messages {
			said = append(said, m.Content)
		}
		s.inputs = append(s.inputs, strings.Join(said, "\n"))
		last := in.Messages[len(in.Messages)-1]
		if call, ok := s.calls[last.Content]; ok && last.Role == provider.User {
			name, args, _ := strings.Cut(call, " ")
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: last.Content, Name: name, Arguments: json.RawMessage(args)}}}, nil
		}
		if last.Role == provider.ToolRole {
			s.results[last.ToolCallID] = last
		}
		return provider.Turn{Text: "done"}, nil
	}}
}

func (s *movedScript) lastInput() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inputs[len(s.inputs)-1]
}

type movedHolds struct {
	mu    sync.Mutex
	into  string
	asked [][]vcs.Recorded
}

func (h *movedHolds) holds(_ context.Context, workspace string, recorded []vcs.Recorded) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asked = append(h.asked, recorded)
	if workspace != h.into {
		return nil
	}
	var folders []string
	for _, r := range recorded {
		folders = append(folders, r.Folder)
	}
	return folders
}

type movedFixture struct {
	e      *core.Engine
	dir    string
	script *movedScript
	holds  *movedHolds
	in     core.Request
}

func movedStart(t *testing.T, calls map[string]string) *movedFixture {
	t.Helper()
	in := request(t)
	in.Loop, in.MemoryScope, in.MaxTurns = core.LoopRequest{Version: 1}, "workspace", 3
	f := &movedFixture{dir: t.TempDir(), script: &movedScript{calls: calls, results: map[string]provider.Message{}}, holds: &movedHolds{}, in: in}
	cfg := core.Config{Directory: f.dir, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: f.script.backend()},
		TurnStart: func(_ context.Context, run core.Run) (core.SavePoint, error) {
			return core.SavePoint{Root: run.Request.Workspace, Branch: "main", Head: movedHead}, nil
		},
		TurnEnd: func(_ context.Context, _ core.Run, p core.SavePoint, _ string, _ vcs.Writes) (core.TurnRange, error) {
			return core.TurnRange{Start: p.Head, End: p.Head}, nil
		},
		ProjectHolds: f.holds.holds,
	}
	e, err := newTestEngine(t, t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	f.e = e
	return f
}

func (f *movedFixture) turn(t *testing.T, id, workspace, prompt string, change func(*core.Request)) core.Run {
	t.Helper()
	r := f.in
	r.RequestID, r.Workspace, r.Prompt = id, workspace, prompt
	if change != nil {
		change(&r)
	}
	run := offerRun(t, f.e, r)
	if run.State != core.Completed {
		t.Fatalf("%s: %s %s", id, run.State, run.Error)
	}
	return run
}

func movedFolder(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func movedErase(t *testing.T, e *core.Engine, run core.Run, word string) {
	t.Helper()
	var at uint64
	for _, ev := range runEvents(t, e, run.ID) {
		if m := ev.Message; at == 0 && m != nil && m.Role == provider.User && strings.HasPrefix(m.Content, word) {
			at = ev.Sequence
		}
	}
	mark, err := e.Forget(t.Context(), core.ForgetRequest{RequestID: "forget", Key: memory.Key{Scope: "workspace", Workspace: run.Request.Workspace},
		Source: &core.ForgetSource{RunID: run.ID, Sequence: at, Start: 0, End: len(word)}})
	if err != nil {
		t.Fatal(err)
	}
	erase := core.EraseRequest{Records: []memory.Key{mark.Entry.Key}}
	scope, err := e.EraseScope(t.Context(), erase)
	if err != nil {
		t.Fatal(err)
	}
	erase.RequestID, erase.Token, erase.OwnerInput = "erase", scope.Token, &core.OwnerInput{}
	if _, err := e.Erase(t.Context(), erase); err != nil {
		t.Fatal(err)
	}
}

func TestMovedFolderContinuesAnEarlierConversationAsACopy(t *testing.T) {
	f := movedStart(t, nil)
	old := f.in.Workspace
	first := f.turn(t, "first", old, "Compose the blue door plan", nil)
	into := movedFolder(t)
	f.holds.into = into

	if got := core.MovedFolders(f.e, t.Context(), into); !slices.Equal(got, []string{old}) {
		t.Fatalf("moved folders = %v, want %s", got, old)
	}
	if want := []vcs.Recorded{{Folder: old, Prefix: "", Commit: movedHead}}; !slices.Equal(f.holds.asked[len(f.holds.asked)-1], want) {
		t.Fatalf("recorded facts = %+v, want %+v", f.holds.asked, want)
	}
	if got := core.MovedFolders(f.e, t.Context(), movedFolder(t)); got != nil {
		t.Fatalf("a folder the project never moved to = %v", got)
	}
	journal := filepath.Join(f.dir, "runs", string(first.ID)+".jsonl")
	before, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}

	for _, from := range []string{"", movedFolder(t)} {
		r := f.in
		r.RequestID, r.Workspace, r.Prompt = "stray"+filepath.Base(from), into, "next step"
		r.Fork = &core.ForkReference{RunID: first.ID, Sequence: first.Sequence, From: from}
		if _, err := f.e.Submit(t.Context(), r); !errors.Is(err, core.ErrConflict) {
			t.Fatalf("a fork into another folder from %q was admitted: %v", from, err)
		}
	}
	continued := f.turn(t, "continued", into, "next step", func(r *core.Request) {
		r.Fork = &core.ForkReference{RunID: first.ID, Sequence: first.Sequence, From: old}
	})
	if continued.Request.Workspace != into || !strings.Contains(f.script.lastInput(), "Compose the blue door plan") {
		t.Fatalf("the continued conversation runs in %s and saw %q", continued.Request.Workspace, f.script.lastInput())
	}
	if after, err := os.ReadFile(journal); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("continuing wrote the original conversation: %v", err)
	}

	movedErase(t, f.e, first, "Compose")
	f.turn(t, "again", into, "again", func(r *core.Request) { r.SessionID = continued.SessionID })
	if seen := f.script.lastInput(); strings.Contains(seen, "Compose") || !strings.Contains(seen, "the blue door plan") {
		t.Fatalf("after the erasure the continued conversation saw %q", seen)
	}
	f.turn(t, "later", into, "later", func(r *core.Request) {
		r.Fork = &core.ForkReference{RunID: first.ID, Sequence: first.Sequence, From: old}
	})
	if seen := f.script.lastInput(); strings.Contains(seen, "Compose") || !strings.Contains(seen, "the blue door plan") {
		t.Fatalf("a conversation continued after the erasure saw %q", seen)
	}
}

func TestMovedFolderSearchFindsTheEarlierConversation(t *testing.T) {
	f := movedStart(t, map[string]string{"find door": `conversation_search {"query":"blue door"}`})
	old := f.in.Workspace
	first := f.turn(t, "first", old, "Paint the blue door", nil)
	into := movedFolder(t)
	f.holds.into = into
	f.turn(t, "find", into, "find door", nil)
	var found core.ConversationThreads
	if err := json.Unmarshal([]byte(f.script.results["find door"].Content), &found); err != nil {
		t.Fatal(err)
	}
	if len(found.Matches) != 1 || found.Matches[0].SessionID != first.SessionID || !found.Matches[0].Moved || found.Matches[0].Title == "" || found.Open != "ctrl+r" {
		t.Fatalf("search from the moved folder: %+v", found)
	}
	f.turn(t, "elsewhere", movedFolder(t), "find door", nil)
	if err := json.Unmarshal([]byte(f.script.results["find door"].Content), &found); err != nil {
		t.Fatal(err)
	}
	if len(found.Matches) != 0 {
		t.Fatalf("a folder this project never moved to found %+v", found.Matches)
	}
}

func TestMovedContinuationUndoesOnlyTurnsMadeHere(t *testing.T) {
	e, submit := changeThread(t, changePorts())
	r := existingBriefRequest(t)
	r.AllowWrite, r.Loop.Version = true, 1
	first := submit(r, changeBrief("First"))
	r.Workspace, r.Fork = existingBriefRequest(t).Workspace, &core.ForkReference{RunID: first.ID, Sequence: first.Sequence, From: first.Request.Workspace}
	own := submit(r, changeBrief("Own"))
	r.SessionID, r.Fork = own.SessionID, nil
	view := submit(r, changeBrief("List"), provider.ToolCall{ID: "list", Name: "list_changes", Arguments: json.RawMessage(`{}`)})
	var rows []struct {
		ID core.RunID `json:"turn_id"`
	}
	if err := json.Unmarshal([]byte(changeResult(t, e, view, "list", false)), &rows); err != nil {
		t.Fatal(err)
	}
	var ids []core.RunID
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	if !slices.Equal(ids, []core.RunID{own.ID}) {
		t.Fatalf("changes listed after the move: %v, want only %s", ids, own.ID)
	}
}
