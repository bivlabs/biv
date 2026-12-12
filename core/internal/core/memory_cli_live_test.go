//go:build client_live

package core_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestMemorySourcesAndCorrectionsThroughIndependentBivCLI(t *testing.T) {
	binary := os.Getenv("BIV_TEST_BINARY")
	if binary == "" {
		t.Fatal("BIV_TEST_BINARY must select an independently built Biv")
	}
	root, err := os.MkdirTemp("/tmp", "memory-core-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	directory, workspace := filepath.Join(root, "core"), filepath.Join(root, "work")
	if err := os.Mkdir(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: directory})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	listener, release, err := server.Listen(directory)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() {
		done <- (&server.Server{Engine: engine}).Serve(ctx, listener, func() error { close(ready); return nil })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("memory fixture server did not stop")
		}
		if err := release(); err != nil {
			t.Error(err)
		}
	})
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	run := func(success bool, args ...string) []byte {
		t.Helper()
		data, err := exec.CommandContext(ctx, binary, append([]string{"--core-socket", server.Socket(directory)}, args...)...).CombinedOutput()
		if (err == nil) != success {
			t.Fatalf("Biv %v: %v\n%s", args, err, data)
		}
		return data
	}
	original, err := engine.Intents.Apply(ctx, intents.Change{ID: "intent", RequestID: "original", Workspace: workspace,
		Document: json.RawMessage(`{"version":1,"original":{"text":"Explain in Korean"},"caller":{"kind":"human"},"native":9007199254740993}`)})
	if err != nil {
		t.Fatal(err)
	}
	change := memory.Change{Key: memory.Key{Scope: "workspace", Workspace: workspace, ID: "language"}, RequestID: "remember", Content: "Prefers Korean explanations",
		Metadata: &memory.Metadata{Kind: "explicit", State: "active", Reason: "Original preference", Sources: []memory.Source{
			{Workspace: workspace, IntentID: "intent", Revision: original.Revision, SHA256: original.SHA256, Quote: "Explain in Korean"},
		}}}
	write := func(success bool, c memory.Change) []byte {
		t.Helper()
		data, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		return run(success, "memory", "change", "--json", string(data))
	}
	var first memory.Entry
	if err := json.Unmarshal(write(true, change), &first); err != nil {
		t.Fatal(err)
	}
	var related memory.Snapshot
	if err := json.Unmarshal(run(true, "memory", "list", "--workspace", workspace, "--related", "--query", "Korean"), &related); err != nil {
		t.Fatal(err)
	}
	if len(related.Entries) != 1 || related.Entries[0].ID != "language" || related.Selection == nil || related.Selection.Strategy != "lexical-v2" {
		t.Fatalf("related CLI did not return its actual selected note: %+v", related)
	}
	if err := json.Unmarshal(run(true, "memory", "list", "--workspace", workspace, "--related", "--query", "astronomy"), &related); err != nil {
		t.Fatal(err)
	}
	if len(related.Entries) != 0 || len(related.Excluded) != 1 || related.Excluded[0].Reason != "not_relevant" {
		t.Fatalf("unrelated memory was used as fallback: %+v", related)
	}
	profile := change
	profile.Key, profile.RequestID = memory.Key{Scope: "user", ID: "profile-language"}, "profile"
	profileMetadata := *change.Metadata
	profileMetadata.Profile = true
	profile.Metadata = &profileMetadata
	write(true, profile)
	if err := json.Unmarshal(run(true, "memory", "list", "--scope", "all", "--workspace", workspace, "--related", "--query", "astronomy"), &related); err != nil {
		t.Fatal(err)
	}
	if len(related.Entries) != 1 || related.Entries[0].ID != "profile-language" ||
		related.Selection == nil || related.Selection.ProfileEntries != 1 {
		t.Fatalf("short profile was not kept separate from query matches: %+v", related)
	}
	source := run(true, "memory", "source", "--workspace", workspace, "--revision", "1", "--index", "0", "language")
	if !strings.Contains(string(source), "9007199254740993") || !strings.Contains(string(source), "Explain in Korean") {
		t.Fatalf("source CLI replaced original content: %s", source)
	}
	bad := change
	bad.RequestID, bad.ExpectedRevision = "bad-source", first.Revision
	meta := *change.Metadata
	meta.Sources = append([]memory.Source(nil), meta.Sources...)
	meta.Sources[0].SHA256 = strings.Repeat("0", 64)
	bad.Metadata = &meta
	write(false, bad)
	change.RequestID, change.ExpectedRevision = "contradiction", first.Revision
	change.Content, change.Metadata.Kind, change.Metadata.State = "Unresolved language alternatives", "inferred", "unresolved"
	change.Metadata.Reason = "The available evidence does not settle the alternatives"
	var unresolved memory.Entry
	if err := json.Unmarshal(write(true, change), &unresolved); err != nil {
		t.Fatal(err)
	}
	var snapshot memory.Snapshot
	if err := json.Unmarshal(run(true, "memory", "list", "--workspace", workspace), &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Entries) != 0 || len(snapshot.Excluded) != 1 || snapshot.Excluded[0].Reason != "unresolved" {
		t.Fatalf("unresolved note became ordinary recall: %+v", snapshot)
	}
	var read memory.Entry
	if err := json.Unmarshal(run(true, "memory", "get", "--workspace", workspace, "language"), &read); err != nil {
		t.Fatal(err)
	}
	if read.RecallStatus != "unresolved" || read.Revision != unresolved.Revision {
		t.Fatalf("explicit read hid state: %+v", read)
	}
	expiredAt := time.Unix(1, 0).UTC()
	change.RequestID, change.ExpectedRevision = "expired", unresolved.Revision
	change.Metadata.State, change.Metadata.ExpiresAt = "active", &expiredAt
	var expired memory.Entry
	if err := json.Unmarshal(write(true, change), &expired); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(run(true, "memory", "list", "--workspace", workspace), &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Entries) != 0 || len(snapshot.Excluded) != 1 || snapshot.Excluded[0].Reason != "expired" {
		t.Fatalf("expired note recalled: %+v", snapshot)
	}
	history := run(true, "memory", "history", "--workspace", workspace, "language")
	var records []memory.Record
	if err := json.Unmarshal(history, &records); err != nil {
		t.Fatal(err)
	}
	if len(records) != 3 || records[0].Change.Content != "Prefers Korean explanations" ||
		records[1].Change.ExpectedRevision != first.Revision || records[2].Change.ExpectedRevision != unresolved.Revision {
		t.Fatalf("correction lineage lost: %s", history)
	}
	stale := change
	stale.RequestID, stale.ExpectedRevision = "stale", first.Revision
	write(false, stale)
	var retained memory.Entry
	if err := json.Unmarshal(run(true, "memory", "get", "--workspace", workspace, "language"), &retained); err != nil {
		t.Fatal(err)
	}
	if retained.Revision != expired.Revision || retained.RecallStatus != "expired" {
		t.Fatalf("stale edit replaced current memory: %+v", retained)
	}
	run(true, "memory", "source", "--workspace", workspace, "--revision", "1", "language")
}
