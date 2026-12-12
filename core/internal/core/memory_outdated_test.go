package core_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestMemoryOutdatedFilesMarkRecalledRecords(t *testing.T) {
	f := newBundleFixture(t)
	outdatedFact := func(path, text, name, content, quote string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(f.workspace, path), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		run, _ := f.said(t, "read "+path, nil)
		result := runEvent(t, f.engine, run, func(e core.Event) bool { return e.Message != nil && e.Message.Role == provider.ToolRole })
		expectStatus(t, f.decide(t, proposed("add", "fact", name, "workspace", "observed", content, pointAt(run, result, quote))), "adopted", "")
	}
	outdatedFact("port.txt", "The service port is 8080.", "fact-service-port", "The service port is 8080.", "8080")
	outdatedFact("cache.txt", "The cache lives in /tmp/cache.", "fact-cache-dir", "The cache lives in /tmp/cache.", "/tmp/cache")
	outdatedFact("build.txt", "Tests need CGO_ENABLED=0 to run.", "fact-tests-cgo", "Tests need CGO_ENABLED=0.", "CGO_ENABLED=0")
	about := func(r *core.Request) { r.MemoryQuery = "service port cache tests" }
	marksOf := func(view memoryView) map[string]string {
		t.Helper()
		marks := map[string]string{}
		for _, entry := range view.projection.Entries {
			marks[entry.ID] = entry.Outdated
		}
		if len(marks) != 3 {
			t.Fatalf("recalled %+v, excluded %+v", view.projection.Entries, view.projection.Excluded)
		}
		data, err := json.Marshal(view.projection.Entries)
		if err != nil || view.projection.Related.Bytes != len(data) {
			t.Fatalf("related bytes %d for %d encoded bytes (%v)", view.projection.Related.Bytes, len(data), err)
		}
		note := memory.OutdatedProjectionNote(view.projection.Entries)
		if marked := note != ""; marked != strings.Contains(view.system, `"outdated":`) || marked && !strings.Contains(view.system, note) {
			t.Fatalf("projection note %t in\n%s", marked, view.system)
		}
		_, events, _, err := f.engine.Snapshot(view.run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if strings.HasPrefix(event.Kind, "question_") || strings.HasPrefix(event.Kind, "approval_") {
				t.Fatalf("recall asked the person: %s", event.Kind)
			}
		}
		return marks
	}

	fresh := marksOf(f.memoryRun(t, about))
	for id, mark := range fresh {
		if mark != "" {
			t.Fatalf("%s marked %q while its file holds its quote", id, mark)
		}
	}
	port := filepath.Join(f.workspace, "port.txt")
	if err := os.WriteFile(port, []byte("The service port is 9090."), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.workspace, "cache.txt")); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"fact-service-port": memory.OutdatedFileChanged, "fact-cache-dir": memory.OutdatedFileGone, "fact-tests-cgo": ""}
	if got := marksOf(f.memoryRun(t, about)); !outdatedEqualMarks(got, want) {
		t.Fatalf("marks %v, want %v", got, want)
	}

	key := memory.Key{Scope: "workspace", Workspace: f.workspace, ID: "fact-service-port"}
	current, err := f.engine.Memory.Get(key)
	if err != nil {
		t.Fatal(err)
	}
	history, err := f.engine.Memory.History(key)
	if err != nil {
		t.Fatal(err)
	}
	kept := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	change, err := memory.KeepChange(current, history, kept)
	if err != nil {
		t.Fatal(err)
	}
	change.RequestID = "keep-port"
	if _, err := f.engine.Memory.Apply(t.Context(), change, memory.Origin{Kind: "owner"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(port, kept.Add(-time.Hour), kept.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	want["fact-service-port"] = ""
	if got := marksOf(f.memoryRun(t, about)); !outdatedEqualMarks(got, want) {
		t.Fatalf("after the keep, marks %v, want %v", got, want)
	}
	if err := os.Chtimes(port, kept.Add(time.Hour), kept.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	want["fact-service-port"] = memory.OutdatedFileChanged
	if got := marksOf(f.memoryRun(t, about)); !outdatedEqualMarks(got, want) {
		t.Fatalf("after a change past the keep, marks %v, want %v", got, want)
	}
}

func outdatedEqualMarks(got, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for id, mark := range want {
		if got[id] != mark {
			return false
		}
	}
	return true
}
