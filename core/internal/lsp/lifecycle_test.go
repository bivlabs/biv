package lsp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestReadonlyRequestsAreDeniedWithoutFileWrites(t *testing.T) {
	f := startFixture(t, "readonly")
	result, err := f.m.Query(boundedTestContext(t), f.server.ID, definitionRequest())
	if err != nil || !result.Current {
		t.Fatalf("readonly negotiation failed: %+v %v", result, err)
	}
	entries, err := os.ReadDir(f.dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "main.go" {
		t.Fatalf("server request wrote files: %v %v", entries, err)
	}
	data, err := os.ReadFile(filepath.Join(f.dir, "main.go"))
	if err != nil || string(data) != originalText {
		t.Fatalf("document edited: %q %v", data, err)
	}
}

func TestProcessFailureAndMalformedProtocolStayFailedAndAreReaped(t *testing.T) {
	for _, mode := range []string{"die", "bad-frame"} {
		t.Run(mode, func(t *testing.T) {
			f := startFixture(t, mode)
			result, err := f.m.Query(boundedTestContext(t), f.server.ID, definitionRequest())
			if err == nil || result.Current {
				t.Fatalf("failed process reported success: %+v %v", result, err)
			}
			if err := f.m.Stop(boundedTestContext(t), f.server.ID); err != nil {
				t.Fatal(err)
			}
			snapshot, err := f.m.Snapshot(f.server.ID)
			if err != nil || snapshot.State != "failed" || snapshot.Error == "" {
				t.Fatalf("failure hidden by stop: %+v %v", snapshot, err)
			}
			if err := syscall.Kill(f.server.PID, 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("process still exists: %v", err)
			}
		})
	}
}

func TestOwnerCancellationAndCloseJoinOwnedProcesses(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	m := New(ctx)
	t.Cleanup(func() {
		cancel()
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	dir := t.TempDir()
	server, err := m.Start(boundedTestContext(t), StartRequest{RequestID: "owner", Workspace: dir,
		Argv: helperArgv("full", "-"), LanguageID: "go"})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(server.PID, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("owner cancellation leaked server: %v", err)
	}
	if _, err := m.Start(t.Context(), server.Request); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed manager restarted: %v", err)
	}
	fresh := New(t.Context())
	defer fresh.Close()
	if len(fresh.List()) != 0 {
		t.Fatal("ephemeral state was replayed")
	}
}
