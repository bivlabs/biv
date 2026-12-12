package core_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestWorkspaceInspectionCountsRootEntriesWithoutFollowingChildren(t *testing.T) {
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		t.Error("workspace inspection contacted a provider")
		return provider.Turn{}, nil
	}})
	root := t.TempDir()
	empty, err := engine.InspectWorkspace(t.Context(), root)
	if err != nil || empty.Kind != "empty" || empty.Entries != 0 || !empty.Complete {
		t.Fatalf("empty workspace: %+v %v", empty, err)
	}
	if err := os.Mkdir(filepath.Join(root, "child"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "child", "nested"), []byte("not counted"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("not read"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	observed, err := engine.InspectWorkspace(t.Context(), root)
	if err != nil || observed.Kind != "existing" || observed.Entries != 3 ||
		observed.Files != 1 || observed.Directories != 1 || observed.Other != 1 ||
		!observed.Complete || observed.CapturedAt.IsZero() {
		t.Fatalf("inspection recursed or followed a child link: %+v %v", observed, err)
	}
	if len(engine.List()) != 0 {
		t.Fatal("inspection created a run")
	}
	for _, tc := range []struct {
		path string
		want error
	}{
		{filepath.Join(root, "missing"), core.ErrNotFound},
		{filepath.Join(root, "file"), core.ErrInvalid},
		{"relative", core.ErrInvalid},
	} {
		if _, err := engine.InspectWorkspace(t.Context(), tc.path); !errors.Is(err, tc.want) {
			t.Fatalf("unexpected inspection error: %v", err)
		}
	}
}

func TestWorkspaceInspectionReportsABoundedLowerCount(t *testing.T) {
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	root := t.TempDir()
	for index := range core.WorkspaceEntryLimit + 1 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("%04d", index)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	result, err := engine.InspectWorkspace(t.Context(), root)
	if err != nil || result.Complete || result.Entries != core.WorkspaceEntryLimit ||
		result.Files != core.WorkspaceEntryLimit || result.Kind != "existing" {
		t.Fatalf("large folder appeared complete or unbounded: %+v %v", result, err)
	}
}
