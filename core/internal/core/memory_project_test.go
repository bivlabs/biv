package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/turnvcs"
	"github.com/bivlabs/biv/core/internal/vcs"
)

const (
	memoryProjectShared = "p-aaaaaaaaaaaaaaaa"
	memoryProjectOther  = "p-cccccccccccccccc"
)

type memoryProjectLookup struct {
	t       *testing.T
	mu      sync.Mutex
	answers map[string]string
	asked   map[string]int
	engine  *core.Engine
}

func newMemoryProjectLookup(t *testing.T) *memoryProjectLookup {
	return &memoryProjectLookup{t: t, answers: map[string]string{}, asked: map[string]int{}}
}

func (l *memoryProjectLookup) set(workspace, project string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.answers[workspace] = project
}

func (l *memoryProjectLookup) times(workspace string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.asked[workspace]
}

func (l *memoryProjectLookup) project(_ context.Context, workspace string) string {
	l.mu.Lock()
	l.asked[workspace]++
	answer, engine := l.answers[workspace], l.engine
	l.mu.Unlock()
	probed := make(chan struct{})
	go func() {
		defer close(probed)
		_, _, _ = engine.Status("memory-project-probe")
	}()
	bounded, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	select {
	case <-probed:
	case <-bounded.Done():
		l.t.Error("the engine asked for a project while holding its lock")
	}
	return answer
}

func memoryProjectFixture(t *testing.T) (*bundleFixture, *memoryProjectLookup) {
	t.Helper()
	lookup := newMemoryProjectLookup(t)
	f := newBundleFixture(t, func(config *core.Config) { config.MemoryProject = lookup.project })
	lookup.mu.Lock()
	lookup.engine = f.engine
	lookup.mu.Unlock()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return f, lookup
}

func memoryProjectFolder(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func memoryProjectLoads(t *testing.T, f *bundleFixture, workspace string) []memory.Key {
	t.Helper()
	f.workspace = workspace
	view := f.memoryRun(t, func(*core.Request) {})
	var keys []memory.Key
	if len(view.bundles) > 0 {
		for _, entry := range view.bundles[len(view.bundles)-1].Entries {
			keys = append(keys, entry.Key)
		}
	}
	return keys
}

func TestMemoryProjectRecordsFollowEveryCopy(t *testing.T) {
	f, lookup := memoryProjectFixture(t)
	a, b, c, d := f.workspace, memoryProjectFolder(t), memoryProjectFolder(t), memoryProjectFolder(t)
	lookup.set(a, memoryProjectShared)
	lookup.set(b, memoryProjectShared)
	lookup.set(c, memoryProjectOther)
	adopted := f.adopt(t, "preference", "preference-reports", "workspace", "Short reports.", "I want short reports.")
	if adopted.Workspace != a || adopted.Metadata.Project != memoryProjectShared {
		t.Fatalf("the record did not take the copy's project: %+v", adopted)
	}
	for workspace, want := range map[string]bool{b: true, c: false, d: false} {
		if got := slices.Contains(memoryProjectLoads(t, f, workspace), adopted.Key); got != want {
			t.Fatalf("%s loads the project record: %v, want %v", workspace, got, want)
		}
	}

	f.workspace = b
	run, event := f.owner(t, "I want very short reports.")
	change := proposed("revise", "preference", "preference-reports", "workspace", "explicit", "Very short reports.",
		pointAt(run, event, "very short reports"))
	change.ExpectedRevision = adopted.Revision
	revised := expectStatus(t, f.decide(t, change), "adopted", "").Entry
	if revised.Key != adopted.Key || !slices.ContainsFunc(revised.Metadata.Sources, func(s memory.Source) bool {
		return s.Workspace == b && s.Project == memoryProjectShared
	}) {
		t.Fatalf("the other copy's correction did not revise the one record: %+v", revised)
	}
	run, event = f.owner(t, "Reports stay short.")
	expectStatus(t, f.decide(t, proposed("add", "preference", "preference-reports", "workspace", "explicit", "Reports stay short.",
		pointAt(run, event, "Reports stay short."))), "rejected", "name_exists")
	f.workspace = c
	run, event = f.owner(t, "I want long reports.")
	unrelated := expectStatus(t, f.decide(t, proposed("add", "preference", "preference-reports", "workspace", "explicit", "Long reports.",
		pointAt(run, event, "long reports"))), "adopted", "").Entry
	if unrelated.Workspace != c || unrelated.Metadata.Project != memoryProjectOther {
		t.Fatalf("an unrelated project shared the name: %+v", unrelated)
	}

	key := core.MemoryProjectKey(f.engine, memory.Key{Scope: "workspace", Workspace: b, ID: "preference-reports"})
	if key != adopted.Key {
		t.Fatalf("forget in a copy names %+v, want %+v", key, adopted.Key)
	}
	if _, err := f.engine.Forget(t.Context(), core.ForgetRequest{Key: key, ExpectedRevision: revised.Revision, RequestID: "forget-in-copy"}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(memoryProjectLoads(t, f, a), adopted.Key) {
		t.Fatal("a record forgotten in one copy still loads in another")
	}
	for _, workspace := range []string{a, b, c} {
		if n := lookup.times(workspace); n != 1 {
			t.Fatalf("%s was looked up %d times, want once per process", workspace, n)
		}
	}
}

func TestMemoryProjectKeepsRecordsKeptByPath(t *testing.T) {
	f, lookup := memoryProjectFixture(t)
	folder, copy := f.workspace, memoryProjectFolder(t)
	old := f.adopt(t, "preference", "preference-tone", "workspace", "Plain words.", "I want plain words.")
	if !memory.ValidProject(old.Metadata.Project) || old.Metadata.Project == memoryProjectShared {
		t.Fatalf("a folder without a project took one: %+v", old)
	}
	lookup.set(folder, memoryProjectShared)
	lookup.set(copy, memoryProjectShared)
	later := f.adopt(t, "preference", "preference-reports", "workspace", "Short reports.", "I want short reports.")
	if later.Workspace != folder || later.Metadata.Project != memoryProjectShared {
		t.Fatalf("a folder that became a copy kept writing by path: %+v", later)
	}
	if bound, err := f.engine.Memory.ProjectFor(folder); err != nil || bound != old.Metadata.Project {
		t.Fatalf("the folder's first binding changed: %q %v", bound, err)
	}
	here, there := memoryProjectLoads(t, f, folder), memoryProjectLoads(t, f, copy)
	if !slices.Contains(here, old.Key) || !slices.Contains(here, later.Key) || slices.Contains(there, old.Key) || !slices.Contains(there, later.Key) {
		t.Fatalf("records by path: folder %v, copy %v", here, there)
	}
}

func memoryProjectGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir, cmd.Env = dir, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.DevNull, "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_ALLOW_PROTOCOL=file", "GIT_AUTHOR_NAME=Fixture", "GIT_COMMITTER_NAME=Fixture",
		"GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_EMAIL=test@example.invalid"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func memoryProjectRepository(t *testing.T, dir, content string) {
	t.Helper()
	memoryProjectGit(t, dir, "init", "-q", "--template=", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "notes"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	memoryProjectGit(t, dir, "add", "notes")
	memoryProjectGit(t, dir, "commit", "-qm", "start")
}

func TestMemoryProjectSharedByRealCopies(t *testing.T) {
	var bound core.Config
	turnvcs.Bind(&bound, vcs.New())
	f := newBundleFixture(t, func(config *core.Config) { config.MemoryProject = bound.MemoryProject })
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	origin, unrelated, plain := f.workspace, memoryProjectFolder(t), memoryProjectFolder(t)
	memoryProjectRepository(t, origin, "the project")
	memoryProjectRepository(t, unrelated, "another project")
	clone, worktree := filepath.Join(memoryProjectFolder(t), "clone"), filepath.Join(memoryProjectFolder(t), "worktree")
	memoryProjectGit(t, origin, "clone", "-q", origin, clone)
	memoryProjectGit(t, origin, "worktree", "add", "-q", worktree)
	adopted := f.adopt(t, "preference", "preference-reports", "workspace", "Short reports.", "I want short reports.")
	for workspace, want := range map[string]bool{clone: true, worktree: true, unrelated: false, plain: false} {
		if got := slices.Contains(memoryProjectLoads(t, f, workspace), adopted.Key); got != want {
			t.Fatalf("%s loads the project record: %v, want %v", workspace, got, want)
		}
	}
}

func memoryProjectNoteCall(t *testing.T, f *bundleFixture, workspace, arguments string) provider.Message {
	t.Helper()
	f.workspace = workspace
	run := f.submit(t, func(r *core.Request) {
		r.Prompt, r.MemoryScope, r.AllowMemoryWrite = "call memory_update "+arguments, "workspace", true
	})
	viewRun(t, f.engine, run.ID)
	return *runEvent(t, f.engine, run.ID, func(e core.Event) bool {
		return e.Message != nil && e.Message.Role == provider.ToolRole && e.Message.ToolCallID == "call"
	}).Message
}

func memoryProjectNotes(t *testing.T, f *bundleFixture, workspace string) []memory.Key {
	t.Helper()
	f.workspace = workspace
	view := f.memoryRun(t, func(*core.Request) {})
	var keys []memory.Key
	for _, exclusion := range view.projection.Excluded {
		if exclusion.Reason == "source_unavailable" {
			t.Fatalf("%s lost a note's source: %+v", workspace, exclusion)
		}
	}
	for _, entry := range view.projection.Entries {
		keys = append(keys, entry.Key)
	}
	return keys
}

func TestMemoryProjectNotesFollowRealCopies(t *testing.T) {
	var bound core.Config
	turnvcs.Bind(&bound, vcs.New())
	f := newBundleFixture(t, func(config *core.Config) { config.MemoryProject = bound.MemoryProject })
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ctx, origin, unrelated, plain := t.Context(), f.workspace, memoryProjectFolder(t), memoryProjectFolder(t)
	memoryProjectRepository(t, origin, "the project")
	memoryProjectRepository(t, unrelated, "another project")
	clone := filepath.Join(memoryProjectFolder(t), "clone")
	memoryProjectGit(t, origin, "clone", "-q", origin, clone)
	old := memory.Key{Scope: "workspace", Workspace: origin, ID: "old-note"}
	if _, err := f.engine.Memory.Apply(ctx, memory.Change{Key: old, RequestID: "old", Content: "Kept by path."}, memory.Origin{Kind: "operator"}); err != nil {
		t.Fatal(err)
	}

	kept := memory.Key{Scope: "workspace", Workspace: origin, ID: "build-steps"}
	if reply := memoryProjectNoteCall(t, f, origin, `{"scope":"workspace","id":"build-steps","request_id":"keep","expected_revision":0,"content":"Run make check before a commit."}`); reply.IsError {
		t.Fatalf("keeping the note failed: %s", reply.Content)
	}
	written, err := f.engine.Memory.Get(kept)
	if err != nil || !memory.ValidProject(written.Project()) {
		t.Fatalf("the note did not take its copy's project: %q %v", written.Project(), err)
	}
	for workspace, want := range map[string]bool{clone: true, unrelated: false, plain: false} {
		keys := memoryProjectNotes(t, f, workspace)
		if slices.Contains(keys, kept) != want || slices.Contains(keys, old) {
			t.Fatalf("%s recalls %v; want the kept note %v and never the note kept by path", workspace, keys, want)
		}
	}

	reply := memoryProjectNoteCall(t, f, clone, fmt.Sprintf(`{"scope":"workspace","id":"build-steps","request_id":"revise","expected_revision":%d,"content":"Run make check and vet before a commit."}`, written.Revision))
	revised, err := f.engine.Memory.Get(kept)
	if reply.IsError || err != nil || revised.Revision == written.Revision || revised.Project() != written.Project() {
		t.Fatalf("the clone's revision did not reach the one note: %s %+v %v", reply.Content, revised, err)
	}
	if _, err := f.engine.Memory.Get(memory.Key{Scope: "workspace", Workspace: clone, ID: "build-steps"}); !errors.Is(err, memory.ErrNotFound) {
		t.Fatalf("the clone kept a second note under the name: %v", err)
	}
	if reply := memoryProjectNoteCall(t, f, clone, `{"scope":"workspace","id":"build-steps","request_id":"again","expected_revision":0,"content":"Another copy of the note."}`); !reply.IsError {
		t.Fatal("adding the name again in the clone was accepted")
	}

	f.workspace = clone
	run, event := f.owner(t, "Vet runs before commits.")
	data, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	fromClone := memory.Source{Workspace: clone, RunID: string(run), Sequence: event.Sequence, SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Project: written.Project()}
	if _, err := f.engine.Memory.Apply(ctx, memory.Change{Key: kept, RequestID: "cite", ExpectedRevision: revised.Revision, Content: "Run make check and vet.",
		Metadata: &memory.Metadata{Kind: "observed", State: "active", Reason: "fixture", Sources: []memory.Source{fromClone}}}, memory.Origin{Kind: "operator"}); err != nil {
		t.Fatal(err)
	}
	for _, workspace := range []string{origin, clone} {
		if !slices.Contains(memoryProjectNotes(t, f, workspace), kept) {
			t.Fatalf("%s does not recall the note its other copy backs", workspace)
		}
	}

	unseen := filepath.Join(memoryProjectFolder(t), "unseen")
	memoryProjectGit(t, origin, "clone", "-q", origin, unseen)
	if operator, err := f.engine.UpdateMemory(ctx, memory.Change{Key: memory.Key{Scope: "workspace", Workspace: unseen, ID: "release-steps"},
		RequestID: "operator", Content: "Tag before a release."}); err != nil || operator.Project() != written.Project() {
		t.Fatalf("an operator note in a copy no run looked up: %q %v", operator.Project(), err)
	}
	still, err := f.engine.UpdateMemory(ctx, memory.Change{Key: old, RequestID: "old-again", ExpectedRevision: 1, Content: "Still kept by path."})
	if err != nil || still.Project() != "" || slices.Contains(memoryProjectNotes(t, f, clone), old) {
		t.Fatalf("a note kept by path spread when revised: %q %v", still.Project(), err)
	}
}
