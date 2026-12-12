package tools

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

type fixtureTrash struct {
	bin   string
	after func()
	fail  error
}

func (f fixtureTrash) Trash(dir *os.File, name string) error {
	if f.fail != nil {
		return f.fail
	}
	if err := os.Rename(filepath.Join(dir.Name(), name), filepath.Join(f.bin, name)); err != nil {
		return err
	}
	if f.after != nil {
		f.after()
	}
	return nil
}

func batchPut(t *testing.T, dir, name, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func batchBytes(t *testing.T, dir, name, want string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || sha256.Sum256(b) != sha256.Sum256([]byte(want)) {
		t.Fatalf("%s: %x, %v", name, b, err)
	}
}

func batchMissing(t *testing.T, dir, name string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s: %v", name, err)
	}
}

func batchPrepare(t *testing.T, root string, targets []BatchTarget, receipts ...CreationReceipt) *PreparedFileBatch {
	t.Helper()
	b, err := PrepareFileBatch(root, targets, receipts)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBatchOwnershipRefusal(t *testing.T) {
	for _, kind := range []string{"created", "edited-user", "unknown", "changed", "mixed-receipts", "mixed-list"} {
		t.Run(kind, func(t *testing.T) {
			root, bin := t.TempDir(), t.TempDir()
			batchPut(t, root, "a", "abc")
			id, err := InspectBatchFile(root, "a")
			if err != nil {
				t.Fatal(err)
			}
			receipts := []CreationReceipt{{"a", true, id}}
			targets := []BatchTarget{{"a", ""}}
			want := "abc"
			switch kind {
			case "edited-user":
				receipts[0].AbsentBefore = false
			case "unknown":
				receipts = nil
			case "changed":
				want = "xyz"
				batchPut(t, root, "a", want)
				ts := time.Unix(0, id.MtimeNS)
				if err := os.Chtimes(filepath.Join(root, "a"), ts, ts); err != nil {
					t.Fatal(err)
				}
			case "mixed-receipts":
				receipts = append(receipts, CreationReceipt{"a", false, id})
			case "mixed-list":
				batchPut(t, root, "b", "user")
				targets = append(targets, BatchTarget{"b", ""})
			}
			b := batchPrepare(t, root, targets, receipts...)
			out, err := b.Apply(false, fixtureTrash{bin: bin})
			if kind == "created" {
				if b.NeedsOwner() || err != nil || !slices.Equal(out.Committed, targets) {
					t.Fatal(out, err)
				}
				batchBytes(t, bin, "a", want)
				return
			}
			if !b.NeedsOwner() || !errors.Is(err, ErrPermission) || len(out.Committed) != 0 || !out.ConsentSpent {
				t.Fatal(out, err)
			}
			batchBytes(t, root, "a", want)
			batchMissing(t, bin, "a")
			if kind == "mixed-list" {
				batchBytes(t, root, "b", "user")
			}
			batchMissing(t, root, stageContainer)
		})
	}
}

func TestBatchCommitAndConsume(t *testing.T) {
	root, bin := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".biv"), 0755); err != nil {
		t.Fatal(err)
	}
	targets := []BatchTarget{{"a", ""}, {"b", "c"}}
	for _, target := range targets {
		batchPut(t, root, target.Source, target.Source)
	}
	b := batchPrepare(t, root, targets)
	b.afterVerify = func(dir *os.File, _ string) {
		if filepath.Dir(filepath.Dir(filepath.Clean(dir.Name()))) != filepath.Join(root, ".biv") {
			t.Fatal(dir.Name())
		}
	}
	id, err := InspectBatchFile(root, "b")
	if err != nil {
		t.Fatal(err)
	}
	out, err := b.Apply(true, fixtureTrash{bin: bin})
	if err != nil || !out.ConsentSpent || !slices.Equal(out.Committed, targets) {
		t.Fatal(out, err)
	}
	moved, err := InspectBatchFile(root, "c")
	if err != nil || moved != id {
		t.Fatal(moved, id, err)
	}
	batchBytes(t, bin, "a", "a")
	for _, name := range []string{"a", "b", ".biv/.biv-staging", stageContainer} {
		batchMissing(t, root, name)
	}
	if _, err := b.Apply(true, nil); !errors.Is(err, ErrBatchSpent) {
		t.Fatal(err)
	}
}

func TestBatchChangeBeforeFirstRename(t *testing.T) {
	root, bin := t.TempDir(), t.TempDir()
	batchPut(t, root, "first", "keep")
	batchPut(t, root, "later", "old")
	b := batchPrepare(t, root, []BatchTarget{{"first", ""}, {"later", ""}})
	b.afterPreflight = func() { batchPut(t, root, "later", "new") }
	out, err := b.Apply(true, fixtureTrash{bin: bin})
	if !errors.Is(err, ErrFileChanged) || len(out.Committed) != 0 || !out.ConsentSpent {
		t.Fatal(out, err)
	}
	batchBytes(t, root, "first", "keep")
	batchBytes(t, root, "later", "new")
	batchMissing(t, bin, "first")
	batchMissing(t, root, stageContainer)
}

func TestBatchStagedContentCheck(t *testing.T) {
	root, bin := t.TempDir(), t.TempDir()
	batchPut(t, root, "source", "aaa")
	b := batchPrepare(t, root, []BatchTarget{{"source", ""}})
	b.afterPreflight = func() { batchPut(t, root, "source", "bbb") }
	out, err := b.Apply(true, fixtureTrash{bin: bin})
	if !errors.Is(err, ErrFileChanged) || len(out.Committed) != 0 || out.RecoveryPath != "" {
		t.Fatal(out, err)
	}
	batchBytes(t, root, "source", "bbb")
	batchMissing(t, bin, "source")
	batchMissing(t, root, stageContainer)
}

func TestBatchRejectsRetargetedDestination(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "folder")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	batchPut(t, root, "source", "stay")
	b := batchPrepare(t, root, []BatchTarget{{"source", "folder/out"}})
	b.afterVerify = func(*os.File, string) {
		if err := os.Rename(dir, dir+"-old"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	out, err := b.Apply(true, nil)
	if !errors.Is(err, ErrFileChanged) || len(out.Committed) != 0 || out.RecoveryPath != "" {
		t.Fatal(out, err)
	}
	batchBytes(t, root, "source", "stay")
	batchMissing(t, root, "folder/out")
	batchMissing(t, root, "folder-old/out")
	batchMissing(t, root, stageContainer)
}

func TestBatchOpenWriterTravelsWithMove(t *testing.T) {
	root := t.TempDir()
	batchPut(t, root, "source", "old")
	writer, err := os.OpenFile(filepath.Join(root, "source"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	targets := []BatchTarget{{"source", "moved"}}
	b := batchPrepare(t, root, targets)
	b.afterVerify = func(*os.File, string) {
		if _, err := writer.WriteAt([]byte("new content"), 0); err != nil {
			t.Fatal(err)
		}
	}
	out, err := b.Apply(true, nil)
	if err != nil || !slices.Equal(out.Committed, targets) {
		t.Fatal(out, err)
	}
	batchBytes(t, root, "moved", "new content")
	batchMissing(t, root, "source")
}

func TestBatchSwappedFileRestoredAfterPrefix(t *testing.T) {
	root, bin := t.TempDir(), t.TempDir()
	targets := []BatchTarget{{"first", ""}, {"later", ""}, {"last", ""}}
	for _, item := range targets {
		batchPut(t, root, item.Source, item.Source)
	}
	b := batchPrepare(t, root, targets)
	out, err := b.Apply(true, fixtureTrash{bin: bin, after: func() {
		if err := os.Rename(filepath.Join(root, "later"), filepath.Join(root, "saved")); err != nil {
			t.Fatal(err)
		}
		batchPut(t, root, "later", "replacement")
	}})
	if !errors.Is(err, ErrFileChanged) || !slices.Equal(out.Committed, targets[:1]) || !out.ConsentSpent || out.RecoveryPath != "" {
		t.Fatal(out, err)
	}
	batchBytes(t, bin, "first", "first")
	batchBytes(t, root, "later", "replacement")
	batchBytes(t, root, "saved", "later")
	batchBytes(t, root, "last", "last")
	batchMissing(t, bin, "later")
	batchMissing(t, root, stageContainer)
	if _, err := b.Apply(true, nil); !errors.Is(err, ErrBatchSpent) {
		t.Fatal(err)
	}
}

func TestBatchMoveCollision(t *testing.T) {
	root := t.TempDir()
	batchPut(t, root, "source", "move")
	targets := []BatchTarget{{"source", "destination"}}
	b := batchPrepare(t, root, targets)
	b.afterVerify = func(*os.File, string) { batchPut(t, root, "destination", "occupant") }
	out, err := b.Apply(true, nil)
	if !errors.Is(err, os.ErrExist) || len(out.Committed) != 0 || out.RecoveryPath != "" {
		t.Fatal(out, err)
	}
	batchBytes(t, root, "destination", "occupant")
	batchBytes(t, root, "source", "move")
	batchMissing(t, root, stageContainer)
	if _, err := PrepareFileBatch(root, targets, nil); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
}

func TestBatchRecoveryRetainsBoth(t *testing.T) {
	root, bin := t.TempDir(), t.TempDir()
	targets := []BatchTarget{{"first", ""}, {"later", "dst"}}
	batchPut(t, root, "first", "first")
	batchPut(t, root, "later", "staged")
	b := batchPrepare(t, root, targets)
	b.afterVerify = func(_ *os.File, name string) {
		if name == "later" {
			batchPut(t, root, "dst", "collision")
			batchPut(t, root, "later", "new save")
		}
	}
	out, err := b.Apply(true, fixtureTrash{bin: bin})
	var recover *BatchRecoveryError
	if !errors.As(err, &recover) || !errors.Is(err, os.ErrExist) || !slices.Equal(recover.Committed, targets[:1]) ||
		!recover.ConsentSpent || recover.RecoveryPath != out.RecoveryPath || filepath.Dir(filepath.Dir(out.RecoveryPath)) != filepath.Join(root, stageContainer) {
		t.Fatal(out, err)
	}
	batchBytes(t, filepath.Dir(out.RecoveryPath), filepath.Base(out.RecoveryPath), "staged")
	batchBytes(t, root, "later", "new save")
	batchBytes(t, root, "dst", "collision")
	batchBytes(t, bin, "first", "first")
}

func TestBatchFinalObjectCheck(t *testing.T) {
	root, bin := t.TempDir(), t.TempDir()
	batchPut(t, root, "source", "content")
	b := batchPrepare(t, root, []BatchTarget{{"source", ""}})
	b.afterVerify = func(dir *os.File, name string) {
		if err := os.Rename(filepath.Join(dir.Name(), name), filepath.Join(root, "saved")); err != nil {
			t.Fatal(err)
		}
		batchPut(t, dir.Name(), name, "content")
	}
	out, err := b.Apply(true, fixtureTrash{bin: bin})
	if !errors.Is(err, ErrFileChanged) || len(out.Committed) != 0 || out.RecoveryPath != "" {
		t.Fatal(out, err)
	}
	batchBytes(t, root, "source", "content")
	batchBytes(t, root, "saved", "content")
	batchMissing(t, bin, "source")
	batchMissing(t, root, stageContainer)
}

func TestBatchFailedTrashRestores(t *testing.T) {
	root := t.TempDir()
	batchPut(t, root, "source", "content")
	b := batchPrepare(t, root, []BatchTarget{{"source", ""}})
	out, err := b.Apply(true, fixtureTrash{fail: os.ErrPermission})
	if !errors.Is(err, os.ErrPermission) || len(out.Committed) != 0 || out.RecoveryPath != "" {
		t.Fatal(out, err)
	}
	batchBytes(t, root, "source", "content")
	batchMissing(t, root, stageContainer)
}

func TestBatchExactRegularFilesOnly(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"*[a]", "regular"} {
		batchPut(t, root, name, "keep")
	}
	if err := os.Symlink("regular", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "folder"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"*[a]", "folder", "link", "../regular", "folder/../regular"} {
		if _, err := PrepareFileBatch(root, []BatchTarget{{path, ""}}, nil); err == nil {
			t.Fatal(path)
		}
	}
	batchBytes(t, root, "regular", "keep")
}
