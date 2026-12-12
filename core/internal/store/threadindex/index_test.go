package threadindex

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func testRows(id, thread string, position int64) RunRows {
	hash := sha256.Sum256([]byte(id))
	return RunRows{Turn: Turn{RunID: id, ThreadID: thread, SessionIndex: position, Workspace: "/w", CreatedNS: position, UpdatedNS: position, Through: 1, State: "completed"},
		Cut:        CutRow{RunID: id, Through: 1, ByteEnd: 2, PrefixSHA256: hash[:], ProjectorVersion: 1},
		Projection: Projection{RunID: id, TopLevel: 1, ThreadCreatedNS: position, Continuation: []byte("{}")},
		Items:      []Item{{RunID: id, ItemID: id + ":1", Kind: "message"}},
		Scans:      []Scan{{RunID: id, Seq: 1}}}
}
func TestAtomicReplacementAndThreadContributions(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	idx, err := OpenIndex(ctx, filepath.Join(dir, "i.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	apply := func(r RunRows) {
		t.Helper()
		if err := idx.ApplyRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	list := func() map[string]Thread {
		t.Helper()
		rows, err := idx.Threads(ctx, ThreadQuery{})
		if err != nil {
			t.Fatal(err)
		}
		by := map[string]Thread{}
		for _, r := range rows {
			by[r.ThreadID] = r
		}
		return by
	}
	root := testRows("r", "s", 1)
	root.Projection.Title = "label"
	root.Projection.LabelRev = 1
	root.Projection.LabelNS = 12
	next := testRows("t", "s", 2)
	next.Turn.UpdatedNS = 15
	fork := testRows("b", "fork", 1)
	fork.Projection.ForkRun = "r"
	fork.Projection.ForkSeq = 1
	sub := testRows("child", "s", 0)
	sub.Projection.TopLevel = 0
	sub.Turn.ParentRun = "r"
	sub.Turn.UpdatedNS = 50
	for _, r := range []RunRows{fork, next, sub, root} {
		apply(r)
	}
	want := list()
	if want["fork"].ParentThread != "s" || want["s"].RootRun != "r" || want["s"].UpdatedNS != 15 || want["s"].TurnCount != 2 {
		t.Fatal(want)
	}
	turns, err := idx.Turns(ctx, "s")
	if err != nil || len(turns) != 2 || turns[0].RunID != "r" || turns[1].RunID != "t" {
		t.Fatalf("turns %v: %v", turns, err)
	}
	bad := root
	bad.Turn.ThreadID = "moved"
	bad.Cut.Through = 2
	bad.Turn.Through = 2
	bad.Items = append([]Item{}, root.Items...)
	bad.Items = append(bad.Items, Item{RunID: "r", ItemID: "r:1", Ordinal: 1, Kind: "duplicate"})
	if err := idx.ApplyRun(ctx, bad); err == nil {
		t.Fatal("accepted duplicate identity")
	}
	c, ok, err := idx.Cut(ctx, "r")
	if err != nil || !ok || !reflect.DeepEqual(c, root.Cut) || !reflect.DeepEqual(list(), want) {
		t.Fatal("partial replacement", c, err)
	}
	items, err := idx.Items(ctx, "r")
	if err != nil || !reflect.DeepEqual(items, root.Items) {
		t.Fatal("partial item replacement", items, err)
	}
	stale := root.Cut
	stale.ByteEnd++
	if err := idx.AdvanceRun(ctx, bad, stale); !errors.Is(err, ErrCutChanged) {
		t.Fatalf("advanced from stale cut: %v", err)
	}
	if err := idx.DeleteRun(ctx, "t"); err != nil {
		t.Fatal(err)
	}
	if th := list()["s"]; th.UpdatedNS != 12 || th.TurnCount != 1 {
		t.Fatal("failed to recompute label activity", th)
	}
	root.Turn.ThreadID = "moved"
	apply(root)
	rows := list()
	if _, ok := rows["s"]; ok || rows["fork"].ParentThread != "moved" {
		t.Fatal("old membership survived", rows)
	}
	if err := idx.DeleteRun(ctx, "r"); err != nil {
		t.Fatal(err)
	}
	if rows := list(); len(rows) != 1 || rows["fork"].ParentThread != "" {
		t.Fatal("stale fork parent", rows)
	}
}
