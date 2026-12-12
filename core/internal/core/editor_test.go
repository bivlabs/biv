package core_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/processes"
)

func finishedEditor(t *testing.T, engine *core.Engine, editor core.Editor) core.Editor {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		view, changed, err := engine.Processes.Snapshot(editor.Process.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		if view.Process.State != processes.Running {
			editor, err = engine.Editor(editor.ID)
			if err != nil {
				t.Fatal(err)
			}
			return editor
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("editor process did not finish")
		}
	}
}

func TestEditorRunsInCoreAndSavesOnlyTheObservedDraftRevision(t *testing.T) {
	config := core.Config{Directory: t.TempDir()}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if engine != nil {
			if err := engine.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	key := drafts.Key{Workspace: t.TempDir(), SessionID: "S1"}
	if _, err := engine.Drafts.Put(t.Context(), drafts.Change{Key: key, RequestID: "initial", Text: "before"}); err != nil {
		t.Fatal(err)
	}
	request := core.EditorRequest{Key: key, RequestID: "editor", ExpectedRevision: 1,
		Argv: []string{"/bin/sh", "-c", `test -t 0 && test -t 1 && printf 'edited\n  text' > "$1"`, "editor"},
		Cols: 80, Rows: 24, Timeout: 10}
	editor, err := engine.StartEditor(t.Context(), request)
	if err != nil || editor.Process == nil || !editor.Process.Request.PTY {
		t.Fatalf("editor did not use a core PTY: %+v %v", editor, err)
	}
	editor = finishedEditor(t, engine, editor)
	pending, err := engine.Editors(key)
	if err != nil || len(pending) != 1 || pending[0].ID != editor.ID || pending[0].Text != nil {
		t.Fatalf("pending editor discovery lost identity or copied large text: %+v %v", pending, err)
	}
	if editor.Process.State != processes.Completed || editor.Text == nil || *editor.Text != "edited\n  text" {
		t.Fatalf("edited candidate: %+v", editor)
	}
	unchanged, err := engine.Drafts.Get(t.Context(), key)
	if err != nil || unchanged.Text != "before" || unchanged.Revision != 1 {
		t.Fatal("external editor silently overwrote the stored composer")
	}
	repeated, err := engine.StartEditor(t.Context(), request)
	if err != nil || repeated.Process.ID != editor.Process.ID {
		t.Fatal("retry spawned another editor")
	}
	finish := core.EditorFinish{RequestID: "save-editor", ExpectedRevision: 1, ContentSHA256: editor.ContentSHA256}
	bad := finish
	bad.ContentSHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
	if _, err := engine.FinishEditor(t.Context(), editor.ID, bad); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("different candidate hash accepted: %v", err)
	}
	receipt, err := engine.FinishEditor(t.Context(), editor.ID, finish)
	if err != nil || receipt.Draft.Revision != 2 || receipt.EditorID != editor.ID || receipt.RequestID != finish.RequestID {
		t.Fatalf("finish receipt: %+v %v", receipt, err)
	}
	saved, err := engine.Drafts.Get(t.Context(), key)
	if err != nil || saved.Text != "edited\n  text" {
		t.Fatalf("candidate not saved: %+v %v", saved, err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine = nil
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	again, err := engine.FinishEditor(t.Context(), editor.ID, finish)
	if err != nil || again != receipt {
		t.Fatalf("editor save receipt changed after restart: %+v %v", again, err)
	}
	pending, err = engine.Editors(key)
	if err != nil || len(pending) != 0 {
		t.Fatalf("saved editor remains pending: %+v %v", pending, err)
	}
}

func TestEditorConflictPreservesBothTheNewDraftAndCandidate(t *testing.T) {
	directory := t.TempDir()
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: directory})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	key := drafts.Key{Workspace: t.TempDir()}
	request := core.EditorRequest{Key: key, RequestID: "editor", Argv: []string{"/bin/sh", "-c", `printf candidate > "$1"`, "editor"},
		Cols: 80, Rows: 24, Timeout: 10}
	editor, err := engine.StartEditor(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	editor = finishedEditor(t, engine, editor)
	if _, err := engine.Drafts.Put(t.Context(), drafts.Change{Key: key, RequestID: "other-client", Text: "newer"}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.FinishEditor(t.Context(), editor.ID, core.EditorFinish{
		RequestID: "stale-save", ContentSHA256: editor.ContentSHA256}); !errors.Is(err, drafts.ErrConflict) {
		t.Fatalf("editor overwrote a newer draft: %v", err)
	}
	preserved, err := engine.Editor(editor.ID)
	if err != nil || preserved.Text == nil || *preserved.Text != "candidate" || preserved.Saved != nil {
		t.Fatalf("conflicted candidate lost: %+v %v", preserved, err)
	}
	if err := os.WriteFile(filepath.Join(directory, "editors", editor.ID, ".draft.txt.swp"), []byte("candidate backup"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := engine.DiscardEditor(editor.ID); err != nil {
		t.Fatal(err)
	}
	discarded, err := engine.Editor(editor.ID)
	if err != nil || !discarded.Discarded || discarded.Text != nil {
		t.Fatalf("discarded candidate remained: %+v %v", discarded, err)
	}
	remaining, err := os.ReadDir(filepath.Join(directory, "editors", editor.ID))
	if err != nil || len(remaining) != 1 || remaining[0].Name() != "session.json" {
		t.Fatalf("discard left editor text backups: %v %v", remaining, err)
	}
}
