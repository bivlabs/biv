package lsp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSelectedEditGuardRejectsOldBytesVersionsAndStoppedServer(t *testing.T) {
	f := startFixture(t, "advanced")
	query := QueryRequest{Method: "rename", Path: "main.go", Character: 3, NewName: "Renamed"}
	first, err := f.m.Query(boundedTestContext(t), f.server.ID, query)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	effect := func(context.Context) error { calls++; return nil }
	if err := f.m.WithCurrentDocuments(boundedTestContext(t), f.server.ID, first.Documents, effect); err != nil || calls != 1 {
		t.Fatalf("current document guard: %v, %d", err, calls)
	}
	writeTestDocument(t, f.dir, originalText+"changed")
	if err := f.m.WithCurrentDocuments(boundedTestContext(t), f.server.ID, first.Documents, effect); !errors.Is(err, ErrConflict) || calls != 1 {
		t.Fatal("changed bytes crossed the edit guard")
	}
	if _, err := f.m.Query(boundedTestContext(t), f.server.ID, query); err != nil {
		t.Fatal(err)
	}
	writeTestDocument(t, f.dir, originalText)
	if err := f.m.WithCurrentDocuments(boundedTestContext(t), f.server.ID, first.Documents, effect); !errors.Is(err, ErrConflict) || calls != 1 {
		t.Fatal("a newer synchronized version accepted the old preview after bytes reverted")
	}
	current, err := f.m.Query(boundedTestContext(t), f.server.ID, query)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.m.Stop(boundedTestContext(t), f.server.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.m.WithCurrentDocuments(boundedTestContext(t), f.server.ID, current.Documents, effect); err == nil || calls != 1 {
		t.Fatal("stopped server authorized an old preview")
	}
}

func TestSelectedEditUpdatesOpenOverlaysBeforeCrossFileQueries(t *testing.T) {
	for _, failedEffect := range []bool{false, true} {
		name := "success"
		if failedEffect {
			name = "partial-effect"
		}
		t.Run(name, func(t *testing.T) {
			f := startFixture(t, "advanced-overlay")
			if err := os.WriteFile(filepath.Join(f.dir, "other.go"), []byte(originalText), 0600); err != nil {
				t.Fatal(err)
			}
			preview, err := f.m.Query(boundedTestContext(t), f.server.ID, QueryRequest{
				Method: "rename", Path: "main.go", Character: 3, NewName: "Renamed", Documents: []string{"other.go"}})
			if err != nil {
				t.Fatal(err)
			}
			effectError := errors.New("fixture failed after changing a file")
			err = f.m.WithCurrentDocuments(boundedTestContext(t), f.server.ID, preview.Documents, func(context.Context) error {
				writeTestDocument(t, f.dir, preview.Candidates[0].Files[0].Text)
				if failedEffect {
					return effectError
				}
				return nil
			})
			if failedEffect && !errors.Is(err, effectError) || !failedEffect && err != nil {
				t.Fatal(err)
			}
			result, err := f.m.Query(boundedTestContext(t), f.server.ID, QueryRequest{
				Method: "completion", Path: "other.go", Character: 3})
			if err != nil || !result.Current {
				t.Fatalf("cross-file query saw the old overlay: %+v %v", result, err)
			}
		})
	}
}

func TestSelectedEditSynchronizationFailureStopsStaleServer(t *testing.T) {
	f := startFixture(t, "advanced")
	preview, err := f.m.Query(boundedTestContext(t), f.server.ID, QueryRequest{
		Method: "rename", Path: "main.go", Character: 3, NewName: "Renamed"})
	if err != nil {
		t.Fatal(err)
	}
	err = f.m.WithCurrentDocuments(boundedTestContext(t), f.server.ID, preview.Documents, func(context.Context) error {
		return os.Remove(filepath.Join(f.dir, "main.go"))
	})
	var synchronization *SynchronizationError
	if !errors.As(err, &synchronization) {
		t.Fatalf("missing synchronization failure: %v", err)
	}
	server, err := f.m.Snapshot(f.server.ID)
	if err != nil || server.State != "failed" {
		t.Fatalf("server with a stale overlay remained usable: %+v %v", server, err)
	}
}
