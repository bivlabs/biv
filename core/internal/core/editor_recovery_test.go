package core

import (
	"errors"
	"testing"

	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/processes"
)

func TestEditorFindsAnAdmittedProcessAfterMissingManifestAcknowledgement(t *testing.T) {
	engine, err := newTestEngine(t, t.Context(), Config{Directory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	editor, err := engine.StartEditor(t.Context(), EditorRequest{Key: drafts.Key{Workspace: t.TempDir()},
		RequestID: "editor", Argv: []string{"/bin/sh", "-c", "read line", "editor"}, Cols: 80, Rows: 24, Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}
	record, err := engine.loadEditor(editor.ID)
	if err != nil {
		t.Fatal(err)
	}
	record.ProcessID = ""
	if err := engine.saveEditor(editor.ID, record); err != nil {
		t.Fatal(err)
	}
	recovered, err := engine.Editor(editor.ID)
	if err != nil || recovered.Process == nil || recovered.Process.ID != editor.Process.ID ||
		recovered.Process.State != processes.Running || recovered.Text != nil {
		t.Fatalf("running editor was mistaken for a prepared file: %+v %v", recovered, err)
	}
	if err := engine.DiscardEditor(editor.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("running candidate discarded after missing acknowledgement: %v", err)
	}
}
