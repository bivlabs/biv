package threadindex

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	store "github.com/bivlabs/biv/core/internal/store/threadindex"
)

func journals(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "runs", "*.jsonl"))
	check(t, err)
	out := make(map[string][]byte)
	for _, path := range paths {
		out[path], err = os.ReadFile(path)
		check(t, err)
	}
	if len(out) == 0 {
		t.Fatal("missing journal fixtures")
	}
	return out
}
func changeLabel(t *testing.T, ctx context.Context, e *core.Engine, revision uint64, label string) uint64 {
	t.Helper()
	event, err := e.ChangeSessionLabel(ctx, core.SessionLabelChange{Workspace: "/work/other", SessionID: "foreign",
		RequestID: fmt.Sprintf("label-%d", revision), ExpectedRevision: revision, Label: label})
	check(t, err)
	return event.Sequence
}

type observedStore struct {
	*store.Index
	commits chan store.CutRow
}

func (s observedStore) ApplyRun(ctx context.Context, r store.RunRows) error {
	err := s.Index.ApplyRun(ctx, r)
	if err == nil {
		s.commits <- r.Cut
	}
	return err
}
func (s observedStore) AdvanceRun(ctx context.Context, r store.RunRows, from store.CutRow) error {
	err := s.Index.AdvanceRun(ctx, r, from)
	if err == nil {
		s.commits <- r.Cut
	}
	return err
}

func TestFeedThenDropAndRebuild(t *testing.T) {
	ctx := testContext(t)
	dir := fixture(t)
	feed := new(core.CommitFeed)
	e := engine(t, ctx, dir, feed)
	path := filepath.Join(privateDir(t), "index.sqlite")
	idx := index(t, ctx, path)
	observed := observedStore{idx, make(chan store.CutRow, 8)}
	x := New(e, idx)
	x.index = observed
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- x.Run(runCtx, feed) }()
	stop := sync.OnceFunc(func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("feed worker: %v", err)
		}
	})
	t.Cleanup(stop)
	commit := func() store.CutRow {
		t.Helper()
		select {
		case c := <-observed.commits:
			return c
		case <-ctx.Done():
			t.Fatal("missing index commit:", ctx.Err())
			return store.CutRow{}
		}
	}
	for range len(e.List()) {
		commit()
	}
	var rev uint64
	for _, label := range []string{"one", "two", "three"} {
		rev = changeLabel(t, ctx, e, rev, label)
		if c := commit(); c.RunID != "foreign" || c.Through != int64(rev) {
			t.Fatalf("wrong feed commit: %+v", c)
		}
		pr, err := idx.Projection(ctx, "foreign")
		check(t, err)
		if pr.Title != label || pr.LabelRev != int64(rev) {
			t.Fatalf("feed at %s: %+v", label, pr)
		}
	}
	stop()
	before := journals(t, dir)
	want := contents(t, ctx, idx)
	check(t, idx.Close())
	for _, s := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(path + s); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
	}
	fresh, err := Rebuild(ctx, e, path)
	check(t, err)
	defer fresh.Close()
	if !bytes.Equal(want, contents(t, ctx, fresh)) {
		t.Fatal("rebuilt rows differ from incremental rows")
	}
	if !reflect.DeepEqual(before, journals(t, dir)) {
		t.Fatal("rebuild modified run journals")
	}
}

func execute(t *testing.T, ctx context.Context, path, stmt string) {
	t.Helper()
	db, err := sqlite.Open(ctx, path, sqlite.Options{})
	check(t, err)
	defer db.Close()
	check(t, db.Write(ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(ctx, stmt); return err }))
}

func TestColdCatchupPreservesCommittedItems(t *testing.T) {
	ctx := testContext(t)
	dir := fixture(t)
	e := engine(t, ctx, dir)
	path := filepath.Join(privateDir(t), "index.sqlite")
	idx := index(t, ctx, path)
	_, events, _, err := e.Snapshot("tool-compat", 0)
	check(t, err)
	const cut = 3
	r := *events[0].Run
	r.Sequence = cut
	r.UpdatedAt = events[cut-1].Time
	prefix, err := core.CommittedPrefix(e, r.ID, cut)
	check(t, err)
	rows, err := Project(r, prefix, events[:cut], core.ToolItemKindLookup(e))
	check(t, err)
	check(t, idx.ApplyRun(ctx, rows))
	check(t, idx.Close())
	idx = index(t, ctx, path)
	execute(t, ctx, path, `CREATE TRIGGER keep_committed BEFORE DELETE ON items WHEN OLD.run_id='tool-compat'
	BEGIN SELECT RAISE(ABORT,'replayed committed items'); END`)
	before := journals(t, dir)
	check(t, New(e, idx).Sync(ctx))
	fresh, err := Rebuild(ctx, e, filepath.Join(privateDir(t), "fresh.sqlite"))
	check(t, err)
	defer fresh.Close()
	if !bytes.Equal(contents(t, ctx, idx), contents(t, ctx, fresh)) {
		t.Fatal("cold suffix differs from full projection")
	}
	if !reflect.DeepEqual(before, journals(t, dir)) {
		t.Fatal("catch-up changed journal bytes")
	}
}

const secret = "foreign-only"

func eraseForeign(t *testing.T, ctx context.Context, e *core.Engine) {
	t.Helper()
	mark, err := e.Forget(ctx, core.ForgetRequest{RequestID: "forget", Key: memory.Key{Scope: "workspace", Workspace: "/work/other"},
		Source: &core.ForgetSource{RunID: "foreign", Sequence: 2, Start: 0, End: len(secret)}})
	check(t, err)
	erase := core.EraseRequest{Records: []memory.Key{mark.Entry.Key}}
	scope, err := e.EraseScope(ctx, erase)
	check(t, err)
	erase.RequestID, erase.Token, erase.OwnerInput = "erase", scope.Token, &core.OwnerInput{}
	_, err = e.Erase(ctx, erase)
	check(t, err)
}

type erasingStore struct {
	*store.Index
	erase func()
}

func (s erasingStore) AdvanceRun(ctx context.Context, r store.RunRows, old store.CutRow) error {
	s.erase()
	return s.Index.AdvanceRun(ctx, r, old)
}

func TestRewriteBetweenProjectionAndSQLCommit(t *testing.T) {
	ctx := testContext(t)
	e := engine(t, ctx, fixture(t))
	i := index(t, ctx, filepath.Join(privateDir(t), "index.sqlite"))
	x := New(e, i)
	check(t, x.Sync(ctx))
	changeLabel(t, ctx, e, 0, secret)
	x.index = erasingStore{i, func() { eraseForeign(t, ctx, e) }}
	check(t, x.Sync(ctx))
	fresh, err := Rebuild(ctx, e, filepath.Join(privateDir(t), "fresh.sqlite"))
	check(t, err)
	defer fresh.Close()
	rows := contents(t, ctx, i)
	if bytes.Contains(rows, []byte(secret)) || !bytes.Equal(rows, contents(t, ctx, fresh)) {
		t.Fatal("published an obsolete prefix after concurrent erasure")
	}
}

func TestEraseReprojectsAndInvalidatedMarkForcesReplay(t *testing.T) {
	ctx := testContext(t)
	dir := fixture(t)
	feed := new(core.CommitFeed)
	e := engine(t, ctx, dir, feed)
	changeLabel(t, ctx, e, 0, secret)
	path := filepath.Join(privateDir(t), "index.sqlite")
	idx := index(t, ctx, path)
	x := New(e, idx)
	check(t, x.Sync(ctx))
	old, ok, err := idx.Cut(ctx, "foreign")
	check(t, err)
	if !ok {
		t.Fatal("missing cut")
	}
	eraseForeign(t, ctx, e)
	before := journals(t, dir)
	check(t, x.Sync(ctx))
	got, ok, err := idx.Cut(ctx, "foreign")
	check(t, err)
	if !ok || got.Through != old.Through || bytes.Equal(got.PrefixSHA256, old.PrefixSHA256) {
		t.Fatalf("rewrite not detected: %+v vs %+v", old, got)
	}
	want := contents(t, ctx, idx)
	if bytes.Contains(want, []byte(secret)) {
		t.Fatal("erased label survived reprojection")
	}
	execute(t, ctx, path, `UPDATE items SET kind='stale' WHERE run_id='foreign'`)
	if bytes.Equal(want, contents(t, ctx, idx)) {
		t.Fatal("fixture failed to change item")
	}
	_, err = x.drain(ctx, feed)
	check(t, err)
	if !bytes.Equal(want, contents(t, ctx, idx)) {
		t.Fatal("equal-digest invalidation failed to replay")
	}
	if !reflect.DeepEqual(before, journals(t, dir)) {
		t.Fatal("indexer modified rewritten journals")
	}
}

func TestSameLengthRewriteAndGoneRuns(t *testing.T) {
	ctx := testContext(t)
	dir := fixture(t)
	path := filepath.Join(privateDir(t), "index.sqlite")
	idx := index(t, ctx, path)
	var old store.CutRow
	if !t.Run("before-restart", func(t *testing.T) {
		e := engine(t, ctx, dir)
		check(t, New(e, idx).Sync(ctx))
		var err error
		old, _, err = idx.Cut(ctx, "tool-compat")
		check(t, err)
	}) {
		return
	}
	source := filepath.Join(dir, "runs", "tool-compat.jsonl")
	b, err := os.ReadFile(source)
	check(t, err)
	rewrite := bytes.Replace(b, []byte("Revised title"), []byte("Updated title"), 1)
	if len(rewrite) != len(b) || bytes.Equal(b, rewrite) {
		t.Fatal("not a same-length rewrite")
	}
	check(t, os.WriteFile(source, rewrite, 0600))
	check(t, os.Remove(filepath.Join(dir, "runs", "foreign.jsonl")))
	f, err := os.OpenFile(filepath.Join(dir, "runs", "private.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	check(t, err)
	_, err = f.WriteString("{bad}\n")
	check(t, err)
	check(t, f.Close())
	e := engine(t, ctx, dir)
	_, _, err = e.Status("private")
	if !errors.Is(err, core.ErrQuarantined) {
		t.Fatalf("expected quarantine, got %v", err)
	}
	before := journals(t, dir)
	check(t, New(e, idx).Sync(ctx))
	next, _, err := idx.Cut(ctx, "tool-compat")
	check(t, err)
	if next.Through != old.Through || next.ByteEnd != old.ByteEnd || bytes.Equal(next.PrefixSHA256, old.PrefixSHA256) {
		t.Fatal("same-length rewrite missed")
	}
	summary, err := idx.Threads(ctx, store.ThreadQuery{})
	check(t, err)
	if !slices.ContainsFunc(summary, func(r store.Thread) bool { return r.ThreadID == "notes" && r.Title == "Updated title" }) {
		t.Fatalf("stale thread %+v", summary)
	}
	for _, id := range []string{"foreign", "private"} {
		_, found, err := idx.Cut(ctx, id)
		check(t, err)
		if found {
			t.Fatal("stale cut", id)
		}
		items, err := idx.Items(ctx, id)
		check(t, err)
		if len(items) != 0 {
			t.Fatal("stale items", id)
		}
		check(t, idx.ReadSearch(ctx, func(reader store.SearchReader) error {
			rows, err := reader.Newest(ctx, id, 1)
			if len(rows) != 0 {
				t.Fatal("stale search metadata", id)
			}
			return err
		}))
		if slices.ContainsFunc(summary, func(r store.Thread) bool { return r.ThreadID == id }) {
			t.Fatal("stale thread", id)
		}
	}
	if !reflect.DeepEqual(before, journals(t, dir)) {
		t.Fatal("indexer modified journals after quarantine")
	}
}

func TestCorruptIndexRebuildsOnlyIntoFreshFile(t *testing.T) {
	ctx := testContext(t)
	dir := fixture(t)
	e := engine(t, ctx, dir)
	before := journals(t, dir)
	path := filepath.Join(privateDir(t), "index.sqlite")
	garbage := bytes.Repeat([]byte("not a database"), 80)
	check(t, os.WriteFile(path, garbage, 0600))
	if i, err := store.OpenIndex(ctx, path); err == nil {
		i.Close()
		t.Fatal("opened corrupt index")
	}
	if i, err := Rebuild(ctx, e, path); !errors.Is(err, fs.ErrExist) {
		if i != nil {
			i.Close()
		}
		t.Fatalf("reused corrupt file: %v", err)
	}
	b, err := os.ReadFile(path)
	check(t, err)
	if !bytes.Equal(b, garbage) {
		t.Fatal("overwrote corrupt input")
	}
	i, err := Rebuild(ctx, e, path+".fresh")
	check(t, err)
	defer i.Close()
	cuts, err := i.Cuts(ctx)
	check(t, err)
	if len(cuts) != 5 || !reflect.DeepEqual(before, journals(t, dir)) {
		t.Fatal("bad rebuild or modified journals")
	}
}

func TestUnsupportedVersionAndAheadCutReplay(t *testing.T) {
	ctx := testContext(t)
	e := engine(t, ctx, fixture(t))
	path := filepath.Join(privateDir(t), "index.sqlite")
	i := index(t, ctx, path)
	x := New(e, i)
	check(t, x.Sync(ctx))
	want := contents(t, ctx, i)
	for _, damage := range []string{"projector_version=0", "projector_version=1", "through=through+100"} {
		execute(t, ctx, path, `UPDATE source_cut SET `+damage+` WHERE run_id='tool-compat';
UPDATE items SET kind='stale' WHERE run_id='tool-compat';
DELETE FROM event_scan WHERE run_id='tool-compat'`)
		check(t, x.Sync(ctx))
		if !bytes.Equal(want, contents(t, ctx, i)) {
			t.Fatal("did not replay", damage)
		}
	}
}
