package memory_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/memory"
)

const (
	projectShared = "p-aaaaaaaaaaaaaaaa"
	projectOther  = "p-cccccccccccccccc"
)

func TestProjectIDNamesEveryCopyOfAFolder(t *testing.T) {
	root := strings.Repeat("a", 40)
	id := memory.ProjectID(root, "")
	if !memory.ValidProject(id) || id != memory.ProjectID(root, "") {
		t.Fatalf("project ID %q is not a stable valid project", id)
	}
	for _, other := range []string{memory.ProjectID(strings.Repeat("b", 40), ""), memory.ProjectID(root, "site/")} {
		if other == id || !memory.ValidProject(other) {
			t.Fatalf("another repository or folder shares %q: %q", id, other)
		}
	}
}

func projectRecord(t *testing.T, workspace, id, project, request string) memory.Change {
	t.Helper()
	change := typedChange(t, workspace, id, "preference", "Short reports.", "short reports")
	change.RequestID, change.Metadata.Project = request, project
	change.Metadata.UID = "m-" + strings.Repeat(string(rune('b'+request[len(request)-1]-'0')), 20)
	change.Metadata.Sources[0].Workspace = workspace
	return change
}

func keyIDs(entries []memory.Entry) []string {
	var ids []string
	for _, entry := range entries {
		ids = append(ids, filepath.Base(entry.Workspace)+"/"+entry.ID)
	}
	return ids
}

func TestSearchReachesTheProjectsOtherCopies(t *testing.T) {
	memory.WithSQLLog(t, checkSearchReachesTheProjectsOtherCopies)
}

func checkSearchReachesTheProjectsOtherCopies(t *testing.T, backend *memory.TestLog) {
	store, err := backend.Open(t, filepath.Join(t.TempDir(), "memory.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := t.TempDir()
	a, b, c := filepath.Join(root, "a"), filepath.Join(root, "b"), filepath.Join(root, "c")
	policy := memory.Origin{Kind: "memory_policy", RunID: "R9"}
	for _, change := range []memory.Change{projectRecord(t, a, "preference-reports", projectShared, "r1"),
		projectRecord(t, c, "preference-tone", projectOther, "r2")} {
		if _, err := store.Apply(t.Context(), change, policy); err != nil {
			t.Fatal(err)
		}
	}
	local := memory.Change{Key: memory.Key{Scope: "workspace", Workspace: a, ID: "note"}, RequestID: "r3", Content: "kept by path"}
	if _, err := store.Apply(t.Context(), local, memory.Origin{Kind: "operator"}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		workspace, project string
		want               []string
	}{
		{b, projectShared, []string{"a/preference-reports"}},
		{a, projectShared, []string{"a/note", "a/preference-reports"}},
		{b, "", nil},
		{c, projectShared, []string{"a/preference-reports", "c/preference-tone"}},
	} {
		snap, err := store.Search(memory.Query{Scope: "workspace", Workspace: test.workspace, Project: test.project})
		if got := keyIDs(snap.Entries); err != nil || !slices.Equal(got, test.want) {
			t.Fatalf("search from %s in %q = %v %v, want %v", filepath.Base(test.workspace), test.project, got, err, test.want)
		}
	}
	for _, query := range []memory.Query{{Scope: "user", Project: projectShared}, {Scope: "workspace", Workspace: b, Project: "p-1"}} {
		if _, err := store.Search(query); !errors.Is(err, memory.ErrInvalid) {
			t.Fatalf("search %+v: %v", query, err)
		}
	}
	held, elsewhere := memory.Key{Scope: "workspace", Workspace: a, ID: "preference-reports"}, memory.Key{Scope: "workspace", Workspace: b, ID: "preference-reports"}
	for _, test := range []struct {
		key     memory.Key
		project string
		want    memory.Key
	}{
		{elsewhere, projectShared, held},
		{elsewhere, projectOther, elsewhere},
		{elsewhere, "", elsewhere},
		{held, projectOther, held},
		{memory.Key{Scope: "user", ID: "preference-reports"}, projectShared, memory.Key{Scope: "user", ID: "preference-reports"}},
	} {
		if got := store.ProjectKey(test.key, test.project); got != test.want {
			t.Fatalf("project key %+v in %q = %+v, want %+v", test.key, test.project, got, test.want)
		}
	}
}

func TestSourceFromAnotherCopyCarriesItsProject(t *testing.T) {
	memory.WithSQLLog(t, checkSourceFromAnotherCopyCarriesItsProject)
}

func checkSourceFromAnotherCopyCarriesItsProject(t *testing.T, backend *memory.TestLog) {
	path := filepath.Join(t.TempDir(), "memory.jsonl")
	store, err := backend.Open(t, path)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	policy := memory.Origin{Kind: "memory_policy", RunID: "R9"}
	first := projectRecord(t, a, "preference-reports", projectShared, "r1")
	if _, err := store.Apply(t.Context(), first, policy); err != nil {
		t.Fatal(err)
	}
	revise := func(request string, change func(*memory.Source)) memory.Change {
		next := projectRecord(t, a, "preference-reports", projectShared, "r1")
		next.RequestID, next.ExpectedRevision, next.Content = request, 1, "Very short reports."
		source := next.Metadata.Sources[0]
		source.Workspace, source.RunID, source.Quote, source.End, source.Project = b, "R2", "very short", 10, projectShared
		change(&source)
		next.Metadata.Sources = []memory.Source{source}
		return next
	}
	for name, change := range map[string]func(*memory.Source){
		"no project":        func(s *memory.Source) { s.Project = "" },
		"another project":   func(s *memory.Source) { s.Project = projectOther },
		"malformed project": func(s *memory.Source) { s.Project = "p-1" },
		"own folder":        func(s *memory.Source) { s.Workspace = a },
	} {
		if _, err := store.Apply(t.Context(), revise("bad-"+strings.ReplaceAll(name, " ", "-"), change), policy); !errors.Is(err, memory.ErrInvalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	untyped := memory.Change{Key: memory.Key{Scope: "workspace", Workspace: a, ID: "note"}, RequestID: "r3", Content: "kept by path",
		Metadata: &memory.Metadata{Kind: "explicit", State: "active", Reason: "fixture", Sources: []memory.Source{{Workspace: a,
			RunID: "R1", Sequence: 1, SHA256: strings.Repeat("a", 64), Project: projectShared}}}}
	if _, err := store.Apply(t.Context(), untyped, memory.Origin{Kind: "operator"}); !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("an untyped note took a project source: %v", err)
	}
	if _, err := store.Apply(t.Context(), revise("r2", func(*memory.Source) {}), policy); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := backend.Open(t, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	entry, err := reopened.Get(first.Key)
	if err != nil || entry.Revision != 2 || entry.Metadata.Sources[0].Workspace != b || entry.Metadata.Sources[0].Project != projectShared {
		t.Fatalf("the other copy's revision did not replay: %+v %v", entry, err)
	}
}

func TestProjectNotesFollowTheirProject(t *testing.T) {
	memory.WithSQLLog(t, checkProjectNotesFollowTheirProject)
}

func projectNoteSource(workspace, project string) *memory.Metadata {
	return &memory.Metadata{Kind: "observed", State: "active", Reason: "fixture", Sources: []memory.Source{{Workspace: workspace,
		RunID: "R2", Sequence: 1, SHA256: strings.Repeat("a", 64), Project: project}}}
}

func checkProjectNotesFollowTheirProject(t *testing.T, backend *memory.TestLog) {
	ctx, path := t.Context(), filepath.Join(t.TempDir(), "memory.jsonl")
	store, err := backend.Open(t, path)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	a, b, c := filepath.Join(root, "a"), filepath.Join(root, "b"), filepath.Join(root, "c")
	operator := memory.Origin{Kind: "operator"}
	note := func(workspace, id string) memory.Key {
		return memory.Key{Scope: "workspace", Workspace: workspace, ID: id}
	}
	shared := memory.Change{Key: note(a, "build"), RequestID: "n1", Content: "Use the make target.", Project: projectShared}
	for _, change := range []memory.Change{shared,
		{Key: note(a, "old"), RequestID: "n2", Content: "Kept by path."},
		{Key: note(c, "other"), RequestID: "n3", Content: "Another project.", Project: projectOther}} {
		if _, err := store.Apply(ctx, change, operator); err != nil {
			t.Fatal(err)
		}
	}
	search := func(store *memory.Store, workspace, project string) []string {
		snap, err := store.Search(memory.Query{Scope: "workspace", Workspace: workspace, Project: project})
		if err != nil {
			t.Fatal(err)
		}
		return keyIDs(snap.Entries)
	}
	if got := search(store, b, projectShared); !slices.Equal(got, []string{"a/build"}) {
		t.Fatalf("another copy found %v", got)
	}
	if got := search(store, b, projectOther); !slices.Equal(got, []string{"c/other"}) {
		t.Fatalf("an unrelated project found %v", got)
	}
	if got := store.ProjectKey(note(b, "build"), projectShared); got != shared.Key {
		t.Fatalf("the note's name resolves to %+v", got)
	}
	if got := store.ProjectKey(note(b, "old"), projectShared); got != note(b, "old") {
		t.Fatalf("a note kept by path resolves to %+v", got)
	}

	replay := shared
	replay.Project = ""
	if entry, err := store.Apply(ctx, replay, operator); err != nil || entry.Revision != 1 {
		t.Fatalf("replay: %+v %v", entry, err)
	}
	from := memory.Change{Key: shared.Key, RequestID: "n4", ExpectedRevision: 1, Content: "Use the make target only.",
		Metadata: projectNoteSource(b, projectShared)}
	if _, err := store.Apply(ctx, from, operator); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Apply(ctx, memory.Change{Key: note(a, "old"), RequestID: "n5", ExpectedRevision: 2, Content: "Still by path.",
		Project: projectShared}, operator); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]memory.Change{
		"user scope": {Key: memory.Key{Scope: "user", ID: "mine"}, RequestID: "x1", Content: "x", Project: projectShared},
		"malformed":  {Key: note(a, "bad"), RequestID: "x2", Content: "x", Project: "p-1"},
		"typed": func() memory.Change {
			c := projectRecord(t, a, "preference-x", projectShared, "x3")
			c.Project = projectShared
			return c
		}(),
		"another project": {Key: note(b, "src"), RequestID: "x4", Content: "x", Project: projectShared, Metadata: projectNoteSource(a, projectOther)},
	} {
		origin := operator
		if change.Metadata.Typed() {
			origin = memory.Origin{Kind: "memory_policy", RunID: "R9"}
		}
		if _, err := store.Apply(ctx, change, origin); !errors.Is(err, memory.ErrInvalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := store.Erase(ctx, memory.EraseRequest{Keys: []memory.Key{note(c, "other")}, RequestID: "erase", Origin: memory.Origin{Kind: "owner"}}); err != nil {
		t.Fatalf("erasing a project note: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	ledger, err := backend.Read(t, path)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range bytes.Split(ledger, []byte("\n")) {
		if bytes.Contains(line, []byte(`"request_id":"n2"`)) && bytes.Contains(line, []byte(`"project"`)) {
			t.Fatalf("a note kept by path stored a project: %s", line)
		}
	}
	reopened, err := backend.Open(t, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	for key, want := range map[memory.Key]string{shared.Key: projectShared, note(a, "old"): "", note(c, "other"): projectOther} {
		if entry, err := reopened.Get(key); err != nil || entry.Project() != want {
			t.Fatalf("%s replayed in %q (%v), want %q", key.ID, entry.Project(), err, want)
		}
	}
	if got := search(reopened, b, projectShared); !slices.Equal(got, []string{"a/build"}) {
		t.Fatalf("after reopening another copy found %v", got)
	}
}
